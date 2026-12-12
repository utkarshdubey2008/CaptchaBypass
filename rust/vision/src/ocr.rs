//! CTC OCR for the image-captcha family (the ddddocr common model).
//!
//! The model is a 64-pixel-tall CTC recogniser over an 8210-entry charset that
//! starts with the blank symbol. Preprocessing has to match the training
//! pipeline exactly or accuracy collapses: resize height to 64 with Lanczos,
//! keep the aspect ratio, convert to luminance afterwards, scale to 0..1, feed
//! as NCHW.

use anyhow::{anyhow, Context, Result};
use image::imageops::FilterType;
use image::DynamicImage;
use ndarray::Array4;
use ort::session::Session;
use ort::value::Tensor;
use serde_json::{json, Value};

/// The charset the default model was trained with, one entry per line.
const CHARSET_TEXT: &str = include_str!("../assets/ddddocr_charset.txt");

fn charset() -> Vec<&'static str> {
    CHARSET_TEXT.split('\n').collect()
}

fn decode(req: &Value) -> Result<DynamicImage> {
    use base64::Engine;
    let b64 = req
        .get("image")
        .and_then(Value::as_str)
        .ok_or_else(|| anyhow!("missing image"))?;
    let bytes = base64::engine::general_purpose::STANDARD
        .decode(b64.trim())
        .context("image is not base64")?;
    image::load_from_memory(&bytes).context("image is not decodable")
}

fn preprocess(img: &DynamicImage) -> Array4<f32> {
    let (w, h) = (img.width().max(1), img.height().max(1));
    let target_h = 64u32;
    let target_w = ((w as f32) * (target_h as f32 / h as f32)).round().max(1.0) as u32;
    let resized = img.resize_exact(target_w, target_h, FilterType::Lanczos3).to_rgb8();
    let mut arr = Array4::<f32>::zeros((1, 1, target_h as usize, target_w as usize));
    for (x, y, px) in resized.enumerate_pixels() {
        // PIL's "L" conversion, which the reference pipeline applies after the
        // resize: L = R*299/1000 + G*587/1000 + B*114/1000.
        let l = (px[0] as f32 * 0.299 + px[1] as f32 * 0.587 + px[2] as f32 * 0.114) / 255.0;
        arr[[0, 0, y as usize, x as usize]] = l;
    }
    arr
}

pub fn run(req: &Value) -> Result<Value> {
    let model = req
        .get("model")
        .and_then(Value::as_str)
        .ok_or_else(|| anyhow!("missing model"))?;
    let threads = req
        .get("threads")
        .and_then(Value::as_u64)
        .unwrap_or(2)
        .clamp(1, 16) as usize;

    let img = decode(req)?;
    let input = preprocess(&img);
    let width = input.shape()[3];

    let mut session = Session::builder()?
        .with_intra_threads(threads)?
        .commit_from_file(model)
        .with_context(|| format!("loading {model}"))?;
    let input_name = session
        .inputs
        .first()
        .map(|i| i.name.clone())
        .ok_or_else(|| anyhow!("model has no inputs"))?;

    let flat = input.into_raw_vec();
    let tensor = Tensor::from_array(([1usize, 1, 64, width], flat))?;
    let out = session.run(ort::inputs![input_name.as_str() => tensor])?;
    let (shape, values) = out[0].try_extract_tensor::<f32>()?;

    // The export writes (sequence, batch, classes); some conversions write
    // (batch, sequence, classes). Normalise on the class count.
    let dims: Vec<usize> = shape.iter().map(|d| *d as usize).collect();
    let classes = *dims.last().unwrap_or(&8210);
    let (steps, stride) = match dims.len() {
        3 if dims[1] == 1 => (dims[0], dims[2]),   // (T, 1, C)
        3 if dims[0] == 1 => (dims[1], dims[2]),   // (1, T, C)
        2 => (dims[0], dims[1]),                   // (T, C)
        _ => return Err(anyhow!("unexpected output shape {dims:?}")),
    };

    let table = charset();
    let mut text = String::new();
    let mut picked: Vec<usize> = Vec::new();
    let mut prev: Option<usize> = None;
    let mut conf_sum = 0.0f64;
    let mut conf_n = 0usize;

    for t in 0..steps {
        let row = &values[t * stride..(t + 1) * stride];
        let best = row
            .iter()
            .enumerate()
            .max_by(|a, b| a.1.partial_cmp(b.1).unwrap_or(std::cmp::Ordering::Equal))
            .map(|(i, _)| i)
            .unwrap_or(0);
        if Some(best) != prev && best != 0 {
            picked.push(best);
            if let Some(ch) = table.get(best) {
                text.push_str(ch);
            }
            // Softmax over the step for a per-character confidence.
            let max = row[best];
            let denom: f32 = row.iter().map(|v| (v - max).exp()).sum();
            conf_sum += 1.0 / denom.max(1e-9) as f64;
            conf_n += 1;
        }
        prev = Some(best);
    }

    let confidence = if conf_n > 0 { conf_sum / conf_n as f64 } else { 0.0 };
    Ok(json!({
        "ok": true,
        "text": text,
        "indices": picked,
        "confidence": (confidence * 1000.0).round() / 1000.0,
        "classes": classes,
        "steps": steps,
    }))
}
