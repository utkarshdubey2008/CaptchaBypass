//! reCAPTCHA image-grid scoring.
//!
//! The classifier is a 14-class YOLOv8 classification model trained on
//! reCAPTCHA tiles. Prompts outside those 14 classes are reported as
//! unsupported so the caller can retry the widget instead of clicking guesses.

use anyhow::{anyhow, Context, Result};
use base64::Engine;
use image::imageops::FilterType;
use image::{DynamicImage, RgbImage};
use ndarray::Array4;
use ort::session::Session;
use ort::value::Tensor;
use serde_json::{json, Value};

/// Model output order, taken from the ONNX metadata (`names`).
const CLASSES: [&str; 14] = [
    "bicycle",
    "bridge",
    "bus",
    "car",
    "chimney",
    "crosswalk",
    "hydrant",
    "motorcycle",
    "mountain",
    "other",
    "palm",
    "stair",
    "tractor",
    "traffic light",
];

/// Prompt normalisation. reCAPTCHA prompts carry articles and plurals; the
/// dataset uses singular labels.
pub fn normalize(prompt: &str) -> Option<&'static str> {
    let mut t = prompt.trim().to_lowercase();
    for article in ["a ", "an ", "the "] {
        if let Some(rest) = t.strip_prefix(article) {
            t = rest.to_string();
        }
    }
    let map: &[(&str, &str)] = &[
        ("bicycle", "bicycle"), ("bicycles", "bicycle"), ("bike", "bicycle"), ("bikes", "bicycle"),
        ("bridge", "bridge"), ("bridges", "bridge"),
        ("bus", "bus"), ("buses", "bus"), ("busses", "bus"),
        ("car", "car"), ("cars", "car"), ("vehicle", "car"), ("vehicles", "car"),
        ("automobile", "car"), ("automobiles", "car"),
        ("chimney", "chimney"), ("chimneys", "chimney"),
        ("crosswalk", "crosswalk"), ("crosswalks", "crosswalk"),
        ("cross walk", "crosswalk"), ("pedestrian crossing", "crosswalk"),
        ("hydrant", "hydrant"), ("hydrants", "hydrant"), ("fire hydrant", "hydrant"),
        ("motorcycle", "motorcycle"), ("motorcycles", "motorcycle"),
        ("motorbike", "motorcycle"), ("motorbikes", "motorcycle"),
        ("mountain", "mountain"), ("mountains", "mountain"), ("hill", "mountain"),
        ("hills", "mountain"), ("mountains or hills", "mountain"),
        ("palm", "palm"), ("palms", "palm"), ("palm tree", "palm"), ("palm trees", "palm"),
        ("stair", "stair"), ("stairs", "stair"), ("staircase", "stair"),
        ("tractor", "tractor"), ("tractors", "tractor"),
        ("traffic light", "traffic light"), ("traffic lights", "traffic light"),
        ("trafficlight", "traffic light"), ("traffic signal", "traffic light"),
        ("traffic signals", "traffic light"), ("street light", "traffic light"),
        ("stoplight", "traffic light"),
    ];
    if let Some((_, want)) = map.iter().find(|(k, _)| *k == t) {
        return Some(want);
    }
    // Longest key first so "fire hydrant" wins over "hydrant".
    let mut keys: Vec<&(&str, &str)> = map.iter().collect();
    keys.sort_by_key(|(k, _)| std::cmp::Reverse(k.len()));
    for (k, want) in keys {
        if t.contains(k) {
            return Some(want);
        }
    }
    None
}

/// Letterbox to a square of `imgsz`, matching the training preprocessing:
/// scale the short side up, centre crop, normalise to 0..1, CHW.
fn preprocess(img: &DynamicImage, imgsz: u32) -> Array4<f32> {
    let (w, h) = (img.width().max(1), img.height().max(1));
    let short = w.min(h) as f32;
    let scale = imgsz as f32 / short;
    let nw = ((w as f32 * scale).round() as u32).max(1);
    let nh = ((h as f32 * scale).round() as u32).max(1);
    let resized = img.resize_exact(nw, nh, FilterType::CatmullRom).to_rgb8();
    let left = (nw.saturating_sub(imgsz)) / 2;
    let top = (nh.saturating_sub(imgsz)) / 2;
    let crop: RgbImage = image::imageops::crop_imm(&resized, left, top, imgsz, imgsz).to_image();

    let mut arr = Array4::<f32>::zeros((1, 3, imgsz as usize, imgsz as usize));
    for (x, y, px) in crop.enumerate_pixels() {
        let (x, y) = (x as usize, y as usize);
        arr[[0, 0, y, x]] = px[0] as f32 / 255.0;
        arr[[0, 1, y, x]] = px[1] as f32 / 255.0;
        arr[[0, 2, y, x]] = px[2] as f32 / 255.0;
    }
    arr
}

fn decode(b64: &str) -> Result<DynamicImage> {
    let data = base64::engine::general_purpose::STANDARD
        .decode(b64.trim())
        .context("tile is not valid base64")?;
    image::load_from_memory(&data).context("tile is not a decodable image")
}

pub fn run(req: &Value) -> Result<Value> {
    let model = req
        .get("model")
        .and_then(Value::as_str)
        .ok_or_else(|| anyhow!("missing model path"))?;
    let prompt = req.get("prompt").and_then(Value::as_str).unwrap_or("");
    let threshold = req.get("threshold").and_then(Value::as_f64).unwrap_or(0.42);
    let imgsz = req
        .get("imgsz")
        .and_then(Value::as_u64)
        .unwrap_or(224)
        .clamp(32, 1024) as u32;
    let threads = req
        .get("threads")
        .and_then(Value::as_u64)
        .unwrap_or(2)
        .clamp(1, 16) as usize;

    let tiles = req
        .get("tiles")
        .and_then(Value::as_array)
        .ok_or_else(|| anyhow!("missing tiles array"))?;
    if tiles.is_empty() {
        return Err(anyhow!("tiles array is empty"));
    }

    let want = normalize(prompt);
    let mut data: Vec<Array4<f32>> = Vec::with_capacity(tiles.len());
    for (i, tile) in tiles.iter().enumerate() {
        let b64 = tile
            .as_str()
            .ok_or_else(|| anyhow!("tile {i} is not a string"))?;
        let img = decode(b64).with_context(|| format!("tile {i}"))?;
        data.push(preprocess(&img, imgsz));
    }

    let mut session = Session::builder()?
        .with_intra_threads(threads)?
        .commit_from_file(model)
        .with_context(|| format!("loading {model}"))?;
    let input_name = session
        .inputs
        .first()
        .map(|i| i.name.clone())
        .ok_or_else(|| anyhow!("model has no inputs"))?;

    let mut per_tile: Vec<Vec<f32>> = Vec::with_capacity(data.len());
    for arr in &data {
        let batch = arr.shape()[0];
        let tensor = Tensor::from_array(([batch, 3, imgsz as usize, imgsz as usize], arr.as_slice().unwrap().to_vec()))?;
        let out = session.run(ort::inputs![input_name.as_str() => tensor])?;
        let (shape, values) = out[0].try_extract_tensor::<f32>()?;
        let cols = *shape.last().unwrap_or(&14) as usize;
        per_tile.push(values.iter().take(cols).cloned().collect());
    }

    let mut clicked: Vec<usize> = Vec::new();
    let mut details: Vec<Value> = Vec::with_capacity(per_tile.len());
    for (i, scores) in per_tile.iter().enumerate() {
        let best = scores
            .iter()
            .enumerate()
            .max_by(|a, b| a.1.partial_cmp(b.1).unwrap_or(std::cmp::Ordering::Equal))
            .map(|(idx, _)| idx)
            .unwrap_or(9);
        let mut hit = false;
        if let Some(target) = want {
            let idx = CLASSES.iter().position(|c| *c == target).unwrap_or(9);
            let conf = *scores.get(idx).unwrap_or(&0.0) as f64;
            // Second rule mirrors the reference: the winner may be the target
            // with a weaker confidence, which is still a hit.
            let best_name = CLASSES.get(best).copied().unwrap_or("other");
            hit = conf >= threshold || (best_name == target && conf >= threshold * 0.75);
            if hit {
                clicked.push(i);
            }
        }
        details.push(json!({
            "i": i,
            "best": CLASSES.get(best).copied().unwrap_or("other"),
            "p": scores.get(best).copied().unwrap_or(0.0),
            "conf": want
                .and_then(|t| CLASSES.iter().position(|c| *c == t))
                .and_then(|idx| scores.get(idx).copied())
                .unwrap_or(0.0),
        }));
    }

    Ok(json!({
        "ok": true,
        "supported": want.is_some(),
        "target": want,
        "imgsz": imgsz,
        "clicked": clicked,
        "tiles": details,
    }))
}
