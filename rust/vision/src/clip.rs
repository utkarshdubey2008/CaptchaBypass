//! hCaptcha canvas reading with MobileCLIP-S0.
//!
//! hCaptcha paints a free-form question over a canvas ("click each image
//! containing a bus"), so no fixed tile classifier applies. The canvas is cut
//! into a grid, every cell is embedded with the quantized MobileCLIP vision
//! encoder, the question is embedded with the text encoder, and the cells that
//! match are answered from the cosine scores.
//!
//! Two decisions live here rather than in the caller:
//!   * the cut between matches and non-matches (Otsu over the scores, with a
//!     floor and a margin), and
//!   * the outlier and drag variants, which are different questions over the
//!     same embeddings.
//!
//! The text encoder is fed through a byte-level BPE ported from the reference
//! implementation, because the model expects the CLIP tokenizer, not a word
//! splitter.

use std::collections::HashMap;

use anyhow::{anyhow, Context, Result};
use image::imageops::FilterType;
use image::DynamicImage;
use ndarray::Array4;
use ort::session::Session;
use ort::value::Tensor;
use regex::Regex;
use serde_json::{json, Value};

const CROP: u32 = 256;
const EMBED_DIM: usize = 512;
const BOS: i64 = 49406;
const EOS: i64 = 49407;
const CONTEXT: usize = 77;

const RELATIVE_MARGIN: f64 = 0.055;
const ABSOLUTE_FLOOR: f64 = 0.185;

// ---------------------------------------------------------------------------
// tokenizer
// ---------------------------------------------------------------------------

struct Tokenizer {
    vocab: HashMap<String, i64>,
    ranks: HashMap<(String, String), usize>,
    byte_enc: HashMap<u8, char>,
}

fn bytes_to_unicode() -> HashMap<u8, char> {
    let mut bs: Vec<u32> = Vec::new();
    bs.extend(33u32..=126);
    bs.extend(161u32..=172);
    bs.extend(174u32..=255);
    let mut cs: Vec<u32> = bs.clone();
    let mut n = 0u32;
    for b in 0u32..256 {
        if !bs.contains(&b) {
            bs.push(b);
            cs.push(256 + n);
            n += 1;
        }
    }
    let mut out = HashMap::new();
    for (b, c) in bs.iter().zip(cs.iter()) {
        if let Some(ch) = char::from_u32(*c) {
            out.insert(*b as u8, ch);
        }
    }
    out
}

impl Tokenizer {
    fn from_json(raw: &Value) -> Result<Self> {
        let model = raw
            .get("model")
            .ok_or_else(|| anyhow!("tokenizer.json has no model"))?;
        let vocab_json = model
            .get("vocab")
            .and_then(Value::as_object)
            .ok_or_else(|| anyhow!("tokenizer.json has no vocab"))?;
        let mut vocab = HashMap::with_capacity(vocab_json.len());
        for (k, v) in vocab_json {
            if let Some(id) = v.as_i64() {
                vocab.insert(k.clone(), id);
            }
        }
        let merges = model
            .get("merges")
            .and_then(Value::as_array)
            .ok_or_else(|| anyhow!("tokenizer.json has no merges"))?;
        let mut ranks = HashMap::with_capacity(merges.len());
        for (i, m) in merges.iter().enumerate() {
            let s = m.as_str().ok_or_else(|| anyhow!("merge is not a string"))?;
            let (a, b) = s
                .split_once(' ')
                .ok_or_else(|| anyhow!("merge has no pair: {s}"))?;
            ranks.insert((a.to_string(), b.to_string()), i);
        }
        Ok(Self { vocab, ranks, byte_enc: bytes_to_unicode() })
    }

    fn bpe(&self, token: &str) -> Vec<String> {
        let chars: Vec<char> = token.chars().collect();
        if chars.is_empty() {
            return Vec::new();
        }
        let mut word: Vec<String> = chars.iter().map(|c| c.to_string()).collect();
        let last = word.pop().unwrap_or_default() + "</w>";
        word.push(last);
        if word.len() < 2 {
            return word;
        }
        loop {
            let mut best: Option<usize> = None;
            let mut best_rank = usize::MAX;
            for i in 0..word.len() - 1 {
                if let Some(r) = self.ranks.get(&(word[i].clone(), word[i + 1].clone())) {
                    if *r < best_rank {
                        best_rank = *r;
                        best = Some(i);
                    }
                }
            }
            let Some(at) = best else { break };
            let first = word[at].clone();
            let second = word[at + 1].clone();
            let mut out: Vec<String> = Vec::with_capacity(word.len());
            let mut i = 0;
            while i < word.len() {
                if i + 1 < word.len() && word[i] == first && word[i + 1] == second {
                    out.push(first.clone() + &second);
                    i += 2;
                } else {
                    out.push(word[i].clone());
                    i += 1;
                }
            }
            word = out;
            if word.len() == 1 {
                break;
            }
        }
        word
    }

    fn encode(&self, text: &str) -> Vec<i64> {
        let pat = Regex::new(r"'s|'t|'re|'ve|'m|'ll|'d|[\w]+|[^\s\w]+").unwrap();
        let mut ids = vec![BOS];
        for chunk in pat.find_iter(&text.to_lowercase()) {
            let mapped: String = chunk
                .as_str()
                .as_bytes()
                .iter()
                .map(|b| self.byte_enc.get(b).copied().unwrap_or('\u{fffd}'))
                .collect();
            for piece in self.bpe(&mapped) {
                if let Some(id) = self.vocab.get(&piece) {
                    ids.push(*id);
                }
            }
        }
        ids.push(EOS);
        if ids.len() > CONTEXT {
            ids.truncate(CONTEXT - 1);
            ids.push(EOS);
        }
        while ids.len() < CONTEXT {
            ids.push(EOS);
        }
        ids
    }
}

// ---------------------------------------------------------------------------
// encoders
// ---------------------------------------------------------------------------

fn l2(v: &mut [f32]) {
    let norm = v.iter().map(|x| x * x).sum::<f32>().sqrt().max(1e-8);
    for x in v.iter_mut() {
        *x /= norm;
    }
}

fn preprocess(img: &DynamicImage) -> Array4<f32> {
    let (w, h) = (img.width().max(1), img.height().max(1));
    let scale = CROP as f32 / w.min(h) as f32;
    let nw = ((w as f32 * scale).round() as u32).max(CROP);
    let nh = ((h as f32 * scale).round() as u32).max(CROP);
    let resized = img.resize_exact(nw, nh, FilterType::CatmullRom).to_rgb8();
    let left = (nw - CROP) / 2;
    let top = (nh - CROP) / 2;
    let crop = image::imageops::crop_imm(&resized, left, top, CROP, CROP).to_image();
    let mut arr = Array4::<f32>::zeros((1, 3, CROP as usize, CROP as usize));
    for (x, y, px) in crop.enumerate_pixels() {
        arr[[0, 0, y as usize, x as usize]] = px[0] as f32 / 255.0;
        arr[[0, 1, y as usize, x as usize]] = px[1] as f32 / 255.0;
        arr[[0, 2, y as usize, x as usize]] = px[2] as f32 / 255.0;
    }
    arr
}

struct Clip {
    vision: Session,
    text: Session,
    tok: Tokenizer,
    vision_input: String,
    text_input: String,
}

impl Clip {
    fn load(vision_path: &str, text_path: &str, tok_path: &str, threads: usize) -> Result<Self> {
        let mut vision = Session::builder()?
            .with_intra_threads(threads)?
            .commit_from_file(vision_path)
            .with_context(|| format!("loading {vision_path}"))?;
        let mut text = Session::builder()?
            .with_intra_threads(threads)?
            .commit_from_file(text_path)
            .with_context(|| format!("loading {text_path}"))?;
        let vision_input = vision
            .inputs
            .first()
            .map(|i| i.name.clone())
            .unwrap_or_else(|| "pixel_values".into());
        let text_input = text
            .inputs
            .first()
            .map(|i| i.name.clone())
            .unwrap_or_else(|| "input_ids".into());
        let raw: Value = serde_json::from_slice(
            &std::fs::read(tok_path).with_context(|| format!("reading {tok_path}"))?,
        )
        .context("parsing tokenizer.json")?;
        Ok(Self {
            vision,
            text,
            tok: Tokenizer::from_json(&raw)?,
            vision_input,
            text_input,
        })
    }

    fn image_embeds(&mut self, cells: &[Array4<f32>]) -> Result<Vec<Vec<f32>>> {
        let n = cells.len();
        if n == 0 {
            return Ok(Vec::new());
        }
        let mut flat: Vec<f32> = Vec::with_capacity(n * 3 * CROP as usize * CROP as usize);
        for c in cells {
            flat.extend_from_slice(c.as_slice().ok_or_else(|| anyhow!("ragged cell"))?);
        }
        let tensor = Tensor::from_array((
            [n, 3, CROP as usize, CROP as usize],
            flat,
        ))?;
        let out = self
            .vision
            .run(ort::inputs![self.vision_input.as_str() => tensor])?;
        let (shape, values) = out[0].try_extract_tensor::<f32>()?;
        let cols = *shape.last().unwrap_or(&(EMBED_DIM as i64)) as usize;
        let mut rows = Vec::with_capacity(n);
        for i in 0..n {
            let mut v = values[i * cols..(i + 1) * cols].to_vec();
            l2(&mut v);
            rows.push(v);
        }
        Ok(rows)
    }

    fn text_embeds(&mut self, prompts: &[String]) -> Result<Vec<Vec<f32>>> {
        let n = prompts.len();
        let mut ids: Vec<i64> = Vec::with_capacity(n * CONTEXT);
        for p in prompts {
            ids.extend(self.tok.encode(p));
        }
        let tensor = Tensor::from_array(([n, CONTEXT], ids))?;
        let out = self
            .text
            .run(ort::inputs![self.text_input.as_str() => tensor])?;
        let (shape, values) = out[0].try_extract_tensor::<f32>()?;
        let cols = *shape.last().unwrap_or(&(EMBED_DIM as i64)) as usize;
        let mut rows = Vec::with_capacity(n);
        for i in 0..n {
            let mut v = values[i * cols..(i + 1) * cols].to_vec();
            l2(&mut v);
            rows.push(v);
        }
        Ok(rows)
    }

    /// Prompt ensembling: mean of the variants, renormalised.
    fn prompt_embed(&mut self, subject: &str) -> Result<Vec<f32>> {
        let prompts = vec![
            format!("a photo of a {subject}"),
            format!("a close-up photo of a {subject}"),
            subject.to_string(),
        ];
        let rows = self.text_embeds(&prompts)?;
        let mut acc = vec![0.0f32; EMBED_DIM];
        for r in &rows {
            for (i, v) in r.iter().enumerate() {
                acc[i] += v / rows.len() as f32;
            }
        }
        l2(&mut acc);
        Ok(acc)
    }
}

fn dot(a: &[f32], b: &[f32]) -> f64 {
    a.iter().zip(b.iter()).map(|(x, y)| (*x as f64) * (*y as f64)).sum()
}

// ---------------------------------------------------------------------------
// question parsing (ported from the reference solver)
// ---------------------------------------------------------------------------

const STOP: &[&str] = &[
    "the", "a", "an", "please", "click", "each", "image", "images", "containing",
    "contains", "select", "all", "every", "on", "of", "that", "which", "this", "in",
    "with", "any", "shown", "below", "picture", "pictures", "photo", "photos",
    "verify", "submit", "then", "and", "or", "is", "are", "you",
];

fn subject(text: &str) -> Option<String> {
    let re = Regex::new(r"[a-z][a-z\-]*").unwrap();
    let words: Vec<String> = re
        .find_iter(&text.to_lowercase())
        .map(|m| m.as_str().to_string())
        .filter(|w| !STOP.contains(&w.as_str()))
        .collect();
    if words.is_empty() {
        return None;
    }
    let start = words.len().saturating_sub(3);
    Some(words[start..].join(" "))
}

enum Parsed {
    Cells(Option<String>),
    Outlier,
    Drag(Option<String>, Option<String>),
}

fn parse_task(task: &str) -> Parsed {
    let t = task.trim().to_lowercase();
    let t = Regex::new(r"\s+").unwrap().replace_all(&t, " ").to_string();

    if Regex::new(r"\b(drag|move|slide)\b").unwrap().is_match(&t) {
        let parts: Vec<&str> = Regex::new(r"\b(?:to|onto|into|over|towards?)\b")
            .unwrap()
            .split(&t)
            .collect();
        let src = parts.first().copied().unwrap_or("");
        let dst = parts.get(1).copied().unwrap_or("");
        return Parsed::Drag(subject(src), subject(dst));
    }
    if Regex::new(
        r"(does not belong|doesn't belong|not belong|different from|odd one|out of place|unusual)",
    )
    .unwrap()
    .is_match(&t)
    {
        return Parsed::Outlier;
    }
    let containing = Regex::new(r"(?:containing|contains|with|of|showing)\s+([a-z][a-z \-]{2,40}?)(?:[.?!,]|$)").unwrap();
    let clicked = Regex::new(r"(?:click|select|choose|pick|tap)\s+(?:on\s+)?([a-z][a-z \-]{2,40}?)(?:[.?!,]|$)").unwrap();
    let found = containing
        .captures(&t)
        .or_else(|| clicked.captures(&t))
        .and_then(|c| c.get(1).map(|m| m.as_str().to_string()));
    Parsed::Cells(found.and_then(|s| subject(&s)).or_else(|| subject(&t)))
}

// ---------------------------------------------------------------------------
// scoring rules
// ---------------------------------------------------------------------------

fn otsu(scores: &[f64]) -> f64 {
    let mut order = scores.to_vec();
    order.sort_by(|a, b| a.partial_cmp(b).unwrap_or(std::cmp::Ordering::Equal));
    if order.len() < 2 {
        return order.first().copied().unwrap_or(0.0);
    }
    let mut best_t = order[0];
    let mut best_v = -1.0;
    for i in 1..order.len() {
        let a = &order[..i];
        let b = &order[i..];
        let ma = a.iter().sum::<f64>() / a.len() as f64;
        let mb = b.iter().sum::<f64>() / b.len() as f64;
        let v = (a.len() * b.len()) as f64 * (ma - mb) * (ma - mb);
        if v > best_v {
            best_v = v;
            best_t = (a[a.len() - 1] + b[0]) / 2.0;
        }
    }
    best_t
}

fn cells_of(img: &DynamicImage, grid: u32) -> Vec<DynamicImage> {
    let (w, h) = (img.width(), img.height());
    let mut out = Vec::with_capacity((grid * grid) as usize);
    for r in 0..grid {
        for c in 0..grid {
            let x0 = (c * w) / grid;
            let y0 = (r * h) / grid;
            let x1 = ((c + 1) * w) / grid;
            let y1 = ((r + 1) * h) / grid;
            out.push(img.crop_imm(x0, y0, x1 - x0, y1 - y0));
        }
    }
    out
}

fn decode_image(req: &Value) -> Result<DynamicImage> {
    let b64 = req
        .get("image")
        .and_then(Value::as_str)
        .ok_or_else(|| anyhow!("missing image"))?;
    use base64::Engine;
    let bytes = base64::engine::general_purpose::STANDARD
        .decode(b64.trim())
        .context("image is not base64")?;
    image::load_from_memory(&bytes).context("image is not decodable")
}

/// tokens returns the encoder's token ids, for tokenizer parity checks.
pub fn tokens(req: &Value) -> Result<Value> {
    let tok_path = req
        .get("tokenizer")
        .and_then(Value::as_str)
        .ok_or_else(|| anyhow!("missing tokenizer"))?;
    let text = req.get("text").and_then(Value::as_str).unwrap_or("");
    let raw: Value = serde_json::from_slice(&std::fs::read(tok_path)?)?;
    let tok = Tokenizer::from_json(&raw)?;
    Ok(json!({"ok": true, "ids": tok.encode(text)}))
}

pub fn run(req: &Value) -> Result<Value> {
    let vision_path = req
        .get("vision_model")
        .and_then(Value::as_str)
        .ok_or_else(|| anyhow!("missing vision_model"))?;
    let text_path = req
        .get("text_model")
        .and_then(Value::as_str)
        .ok_or_else(|| anyhow!("missing text_model"))?;
    let tok_path = req
        .get("tokenizer")
        .and_then(Value::as_str)
        .ok_or_else(|| anyhow!("missing tokenizer"))?;
    let task = req.get("task").and_then(Value::as_str).unwrap_or("");
    let grid = req
        .get("grid")
        .and_then(Value::as_u64)
        .unwrap_or(3)
        .clamp(2, 6) as u32;
    let threads = req
        .get("threads")
        .and_then(Value::as_u64)
        .unwrap_or(2)
        .clamp(1, 16) as usize;
    let requested_mode = req.get("mode").and_then(Value::as_str).unwrap_or("cells");

    let img = decode_image(req)?;
    let cells = cells_of(&img, grid);

    let mut clip = Clip::load(vision_path, text_path, tok_path, threads)?;
    let arrs: Vec<Array4<f32>> = cells.iter().map(preprocess).collect();
    let feats = clip.image_embeds(&arrs)?;

    let parsed = if requested_mode == "drag" {
        match parse_task(task) {
            Parsed::Drag(s, t) => Parsed::Drag(s, t),
            _ => Parsed::Drag(None, None),
        }
    } else {
        parse_task(task)
    };

    match parsed {
        Parsed::Drag(src, dst) => {
            let mut out = json!({"mode": "clip-drag", "cells": []});
            let mut source: Option<usize> = None;
            let mut target: Option<usize> = None;
            if let Some(ref s) = src {
                let emb = clip.prompt_embed(s)?;
                let scores: Vec<f64> = feats.iter().map(|f| dot(f, &emb)).collect();
                let idx = argmax(&scores);
                source = Some(idx);
                out["source"] = json!(idx);
                out["source_score"] = json!(round3(scores[idx]));
            }
            if let Some(ref t) = dst {
                let emb = clip.prompt_embed(t)?;
                let mut scores: Vec<f64> = feats.iter().map(|f| dot(f, &emb)).collect();
                if let Some(s) = source {
                    scores[s] = -1.0;
                }
                let idx = argmax(&scores);
                target = Some(idx);
                out["target"] = json!(idx);
                out["target_score"] = json!(round3(scores[idx]));
            }
            Ok(out)
        }
        Parsed::Outlier => {
            let mut centre = vec![0.0f32; EMBED_DIM];
            for f in &feats {
                for (i, v) in f.iter().enumerate() {
                    centre[i] += v / feats.len() as f32;
                }
            }
            l2(&mut centre);
            let scores: Vec<f64> = feats.iter().map(|f| dot(f, &centre)).collect();
            let idx = argmin(&scores);
            let rounded: Vec<f64> = scores.iter().map(|s| round3(*s)).collect();
            Ok(json!({"mode": "clip-outlier", "cells": [idx], "scores": rounded}))
        }
        Parsed::Cells(Some(ref subj)) => {
            let emb = clip.prompt_embed(subj)?;
            let scores: Vec<f64> = feats.iter().map(|f| dot(f, &emb)).collect();
            let top = argmax(&scores);
            let cut = otsu(&scores)
                .max(ABSOLUTE_FLOOR)
                .max(scores[top] - 2.0 * RELATIVE_MARGIN);
            let mut picked: Vec<usize> = scores
                .iter()
                .enumerate()
                .filter(|(_, s)| **s >= cut)
                .map(|(i, _)| i)
                .collect();
            if picked.is_empty() {
                picked.push(top);
            }
            picked.sort_by(|a, b| scores[*b].partial_cmp(&scores[*a]).unwrap_or(std::cmp::Ordering::Equal));
            let rounded: Vec<f64> = scores.iter().map(|s| round3(*s)).collect();
            let mut reply = json!({
                "mode": "clip",
                "subject": subj,
                "cells": picked,
                "scores": rounded,
                "cut": round3(cut),
            });
            if req.get("debug").and_then(Value::as_bool).unwrap_or(false) {
                reply["image_probe"] = json!(feats.first().map(|f| f[..5].to_vec()));
                reply["pixel_probe"] = json!(arrs.first().map(|a| vec![
                    a[[0, 0, 0, 0]], a[[0, 0, 0, 1]], a[[0, 0, 0, 2]],
                    a[[0, 1, 0, 0]], a[[0, 2, 0, 0]], a[[0, 0, 128, 128]],
                ]));
                reply["pixel_mean"] = json!(arrs.first().map(|a| {
                    a.iter().sum::<f32>() / a.len() as f32
                }));
                reply["image_embeds"] = json!(feats);
                if let Some(a) = arrs.first() {
                    use base64::Engine;
                    let raw: Vec<u8> = a.iter().flat_map(|v| v.to_le_bytes()).collect();
                    reply["pixel_dump"] = json!(base64::engine::general_purpose::STANDARD.encode(raw));
                }
                reply["text_probe"] = json!(emb[..5].to_vec());
            }
            Ok(reply)
        }
        Parsed::Cells(None) => {
            // No subject to look for: fall back to the outlier question, which
            // needs no vocabulary.
            let mut centre = vec![0.0f32; EMBED_DIM];
            for f in &feats {
                for (i, v) in f.iter().enumerate() {
                    centre[i] += v / feats.len() as f32;
                }
            }
            l2(&mut centre);
            let scores: Vec<f64> = feats.iter().map(|f| dot(f, &centre)).collect();
            let idx = argmin(&scores);
            Ok(json!({"mode": "clip-outlier", "cells": [idx]}))
        }
    }
}

fn argmax(v: &[f64]) -> usize {
    let mut best = 0;
    for (i, x) in v.iter().enumerate() {
        if *x > v[best] {
            best = i;
        }
    }
    best
}

fn argmin(v: &[f64]) -> usize {
    let mut best = 0;
    for (i, x) in v.iter().enumerate() {
        if *x < v[best] {
            best = i;
        }
    }
    best
}

fn round3(x: f64) -> f64 {
    (x * 1000.0).round() / 1000.0
}
