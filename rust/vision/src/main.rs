//! cfvision: the vision sidecar for captchabypass.
//!
//! One process, one JSON request on stdin, one JSON reply on stdout. The Go
//! service stays free of cgo and of image maths; everything that needs tensors
//! lives here.
//!
//! Subcommands:
//!   tiles  score reCAPTCHA grid cells against a prompt
//!   clip   image and text embeddings for the hCaptcha canvas path
//!   ocr    CTC decoding for the image-captcha family
//!
//! The ONNX Runtime shared object is loaded at run time (`ort` with
//! `load-dynamic`), so this binary builds with no vendor SDK and the library can
//! be swapped without rebuilding.

mod clip;
mod ocr;
mod tiles;

use std::io::Read;

use serde_json::{json, Value};

fn main() {
    let mut args = std::env::args().skip(1);
    let cmd = args.next().unwrap_or_default();

    let mut raw = String::new();
    if let Err(err) = std::io::stdin().read_to_string(&mut raw) {
        return emit(json!({"ok": false, "error": format!("stdin: {err}")}));
    }
    let req: Value = match serde_json::from_str(if raw.trim().is_empty() { "{}" } else { &raw }) {
        Ok(v) => v,
        Err(err) => return emit(json!({"ok": false, "error": format!("json: {err}")})),
    };

    let result = match cmd.as_str() {
        "tiles" => tiles::run(&req),
        "clip" => clip::run(&req),
        "tokens" => clip::tokens(&req),
        "ocr" => ocr::run(&req),
        "info" => Ok(json!({
            "ok": true,
            "name": "cfvision",
            "version": env!("CARGO_PKG_VERSION"),
            "ort": std::env::var("ORT_DYLIB_PATH").unwrap_or_default(),
            "features": ["tiles", "clip", "ocr"],
        })),
        other => Err(anyhow::anyhow!(
            "unknown subcommand {other:?}; expected tiles, clip, ocr, info"
        )),
    };

    match result {
        Ok(v) => emit(v),
        Err(err) => emit(json!({"ok": false, "error": err.to_string()})),
    }
}

fn emit(value: Value) {
    println!("{value}");
}
