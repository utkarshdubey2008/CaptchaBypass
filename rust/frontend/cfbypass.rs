//! cfbypass — JSON front end for cfsolve.
//!
//! One invocation runs one task and prints a single JSON object on the last stdout line.
//! Artifacts (payloads, scripts, disassemblies) are written to `--out` when given.
//!
//! Modes:
//!   auto          solve a Turnstile widget or clear a challenge page, whichever the URL serves
//!   turnstile     solve a widget (sitekey renders it on a blank page; --html uses your page)
//!   clearance     clear a challenge page: cf_clearance, the cookie jar, and the protected page
//!   clearance-html  clear a challenge page you already fetched (--html), honouring --set-cookie
//!   first-payload send only the widget's first payload, for analysis
//!   prepare       build the iframe encoder and payload field map without sending anything
//!   deobfuscate   deobfuscate a challenge script (--html file.js), writes --out

use std::fs;
use std::io::Write;
use std::process::ExitCode;
use std::sync::Mutex;
use std::time::Instant;

use cfsolve::{Browser, Clearance, FetchedPage, Options, Outcome, PageSource, Sink, Turnstile, Url, Widget};
use wreq::StatusCode;

struct FsSink {
    dir: Option<String>,
    artifacts: Mutex<Vec<(String, usize)>>,
    progress: Mutex<Vec<String>>,
}

impl Sink for FsSink {
    fn artifact(&self, name: &str, contents: &[u8]) -> anyhow::Result<()> {
        if let Some(dir) = &self.dir {
            let _ = fs::create_dir_all(dir);
            let path = format!("{dir}/{name}");
            fs::write(&path, contents)?;
        }
        self.artifacts.lock().unwrap().push((name.to_string(), contents.len()));
        Ok(())
    }
    fn progress(&self, message: &str) {
        self.progress.lock().unwrap().push(message.to_string());
        let _ = writeln!(std::io::stderr(), "{message}");
    }
}

fn arg(args: &[String], name: &str) -> Option<String> {
    let mut it = args.iter();
    while let Some(a) = it.next() {
        if a == name {
            return it.next().cloned();
        }
        if let Some(v) = a.strip_prefix(&format!("{name}=")) {
            return Some(v.to_string());
        }
    }
    None
}

fn fail(message: String) -> ExitCode {
    println!("{{\"ok\":false,\"error\":{}}}", serde_json::to_string(&message).unwrap());
    ExitCode::from(1)
}

fn usage() -> ExitCode {
    eprintln!(
        "usage: cfbypass --url <URL> --mode <mode> [--sitekey K] [--action A] [--cdata C]\n\
         \x20      [--html FILE] [--set-cookie 'name=value;...'] [--proxy URL]\n\
         \x20      [--fingerprint FILE] [--out DIR] [--iframe URL]"
    );
    ExitCode::from(2)
}

fn main() -> ExitCode {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let mode = arg(&args, "--mode").unwrap_or_else(|| "auto".into());

    // deobfuscate works on a local script and needs no browser or profile
    if mode == "deobfuscate" {
        let Some(path) = arg(&args, "--html").or_else(|| arg(&args, "--in")) else {
            return usage();
        };
        let source = match fs::read_to_string(&path) {
            Ok(s) => s,
            Err(e) => return fail(format!("reading {path}: {e}")),
        };
        let started = Instant::now();
        return match cfsolve::deobfuscate(source) {
            Ok(d) => {
                let out = arg(&args, "--out").unwrap_or_else(|| "/tmp/cfsolve-deobfuscated.js".into());
                let _ = fs::write(&out, &d.text);
                let unconverged = d.unconverged.map(|u| u.to_string()).unwrap_or_default();
                println!(
                    "{}",
                    serde_json::json!({
                        "ok": true, "type": "deobfuscated", "out": out,
                        "bytes_in": fs::metadata(&path).map(|m| m.len()).unwrap_or(0),
                        "bytes_out": d.text.len(), "unconverged": unconverged,
                        "elapsed_ms": started.elapsed().as_millis(),
                    })
                );
                ExitCode::SUCCESS
            }
            Err(e) => fail(format!("deobfuscate: {e:#}")),
        };
    }

    let Some(url) = arg(&args, "--url").or_else(|| arg(&args, "--page")).or_else(|| arg(&args, "--iframe"))
    else {
        return usage();
    };
    let fingerprint = arg(&args, "--fingerprint")
        .unwrap_or_else(|| "/tmp/opencode/cfsolve/profiles/safari-26-ios.json".into());
    let proxy = arg(&args, "--proxy");
    let sitekey = arg(&args, "--sitekey");
    let action = arg(&args, "--action");
    let cdata = arg(&args, "--cdata");
    let html_file = arg(&args, "--html");
    let out_dir = arg(&args, "--out");

    let url: Url = match url.parse() {
        Ok(u) => u,
        Err(e) => return fail(format!("bad url: {e}")),
    };

    let user_agent = fs::read_to_string(&fingerprint)
        .ok()
        .and_then(|s| serde_json::from_str::<serde_json::Value>(&s).ok())
        .and_then(|v| {
            v.get("transport")
                .and_then(|t| t.get("headers"))
                .and_then(|h| h.get("User-Agent"))
                .and_then(|u| u.as_str())
                .map(str::to_string)
        })
        .unwrap_or_default();

    let browser = match Browser::read(&fingerprint) {
        Ok(b) => b,
        Err(e) => return fail(format!("profile: {e}")),
    };

    let sink = std::sync::Arc::new(FsSink {
        dir: out_dir.clone(),
        artifacts: Mutex::new(Vec::new()),
        progress: Mutex::new(Vec::new()),
    });
    let options = Options {
        proxy: proxy.clone(),
        trusted_root: None,
        sink: Some(sink.clone()),
    };

    let runtime = match tokio::runtime::Builder::new_multi_thread().enable_all().build() {
        Ok(r) => r,
        Err(e) => return fail(format!("runtime: {e}")),
    };

    let started = Instant::now();
    let html = html_file.as_ref().map(|p| fs::read_to_string(p).unwrap_or_default());

    let result = runtime.block_on(async {
        match mode.as_str() {
            "turnstile" => {
                let page = if let Some(h) = html.clone() {
                    PageSource::Html { html: h, referrer_policy: None }
                } else if sitekey.is_some() {
                    PageSource::Blank
                } else {
                    PageSource::Navigate
                };
                let widget = sitekey.map(|k| Widget { sitekey: k, action: action.clone(), cdata: cdata.clone() });
                let t = Turnstile { url: url.clone(), page, widget };
                browser.solve_turnstile(t, &options).await.map(Outcome::Token)
            }
            "clearance" => browser.clear(&url, &options).await.map(Outcome::Cleared),
            "clearance-html" => {
                let Some(h) = html.clone() else {
                    return Err(cfsolve::Error::Config(anyhow::anyhow!("clearance-html needs --html")));
                };
                let set_cookies = Vec::new();
                let page = FetchedPage {
                    url: url.clone(),
                    status: StatusCode::FORBIDDEN,
                    html: h,
                    referrer_policy: None,
                    set_cookies,
                };
                browser.clear_fetched(page, &options).await.map(Outcome::Cleared)
            }
            "prepare" => {
                let iframe = arg(&args, "--iframe").unwrap_or_else(|| url.to_string());
                let iframe: Url = match iframe.parse() {
                    Ok(u) => u,
                    Err(e) => return Err(cfsolve::Error::Config(anyhow::anyhow!("bad iframe: {e}"))),
                };
                browser.prepare(iframe, &options).await.map(|()| Outcome::Token(String::new()))
            }
            "first-payload" => {
                let widget = sitekey.map(|k| Widget { sitekey: k, action: action.clone(), cdata: cdata.clone() });
                browser
                    .send_first_payload(&url, widget.as_ref(), &options)
                    .await
                    .map(|()| Outcome::Token(String::new()))
            }
            _ => browser.solve(&url, &options).await,
        }
    });
    let elapsed_ms = started.elapsed().as_millis();

    let artifacts: Vec<serde_json::Value> = sink
        .artifacts
        .lock()
        .unwrap()
        .iter()
        .map(|(n, l)| serde_json::json!({"name": n, "bytes": l}))
        .collect();
    let progress: Vec<String> = sink.progress.lock().unwrap().clone();

    let out = match result {
        Ok(Outcome::Token(token)) => {
            if token.is_empty() {
                // prepare / first-payload: no token exists, the artifacts are the result
                serde_json::json!({
                    "ok": true, "type": mode, "out": out_dir, "artifacts": artifacts,
                    "progress": progress, "mode": mode, "elapsed_ms": elapsed_ms,
                    "user_agent": user_agent, "proxy": proxy,
                })
            } else {
                serde_json::json!({
                    "ok": true, "type": "token", "token": token, "mode": mode,
                    "artifacts": artifacts, "user_agent": user_agent, "proxy": proxy,
                    "elapsed_ms": elapsed_ms,
                })
            }
        }
        Ok(Outcome::Cleared(c)) => clearance_json(&c, &mode, &user_agent, &proxy, elapsed_ms, &artifacts, &out_dir),
        Err(e) => serde_json::json!({
            "ok": false, "error": format!("{e:#}"), "mode": mode,
            "progress": progress, "elapsed_ms": elapsed_ms,
        }),
    };

    println!("{out}");
    if out["ok"].as_bool().unwrap_or(false) { ExitCode::SUCCESS } else { ExitCode::from(1) }
}

fn clearance_json(
    c: &Clearance,
    mode: &str,
    user_agent: &str,
    proxy: &Option<String>,
    elapsed_ms: u128,
    artifacts: &[serde_json::Value],
    out_dir: &Option<String>,
) -> serde_json::Value {
    let cookies: Vec<serde_json::Value> = c
        .cookies
        .iter()
        .map(|k| serde_json::json!({"name": k.name(), "value": k.value()}))
        .collect();
    serde_json::json!({
        "ok": true, "type": "clearance", "cf_clearance": c.clearance,
        "cookies": cookies, "http": c.page.status.as_u16(),
        "page_url": c.page.url.as_str(), "html_bytes": c.page.html.len(),
        "mode": mode, "artifacts": artifacts, "out": out_dir,
        "user_agent": user_agent, "proxy": proxy, "elapsed_ms": elapsed_ms,
    })
}
