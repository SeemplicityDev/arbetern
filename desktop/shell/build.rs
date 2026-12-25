use std::{
    env, fs,
    path::{Path, PathBuf},
};

const COMMANDS: &[&str] = &[
    "connect_state",
    "check_host",
    "sign_in",
    "cancel_sign_in",
    "open_connection",
    "forget_connection",
];

const FONT_PREFIX: &str = "../vendor/fonts/";
const TOKENS: &str = "ui/css/tokens.css";

fn main() {
    let shell = PathBuf::from(env::var("CARGO_MANIFEST_DIR").expect("CARGO_MANIFEST_DIR"));
    let ui = shell.join("../../ui");
    let generated = shell.join("local/gen");
    console_theme(&ui, &generated);
    println!("cargo:rerun-if-changed=local/index.html");
    println!("cargo:rerun-if-changed=local/connect.css");
    println!("cargo:rerun-if-changed=local/connect.js");

    // Listing the app's commands puts them behind the ACL too; without a manifest every window could call them.
    let attributes = tauri_build::Attributes::new()
        .app_manifest(tauri_build::AppManifest::new().commands(COMMANDS));
    tauri_build::try_build(attributes).expect("tauri build script");
}

// The connect window wears the console's default theme, light or dark as the system is.
fn console_theme(ui: &Path, out: &Path) {
    let sheet = ui.join("css/tokens.css");
    println!("cargo:rerun-if-changed={}", sheet.display());
    let css = fs::read_to_string(&sheet).expect(TOKENS);

    let mut theme = format!("/* Generated from {TOKENS} by build.rs. */\n");
    for face in blocks(&css, "@font-face {") {
        theme.push_str(&format!(
            "@font-face {{{}}}\n",
            face.replace(FONT_PREFIX, "fonts/")
        ));
    }
    let base = block(&css, ":root {");
    let light = block(&css, "[data-theme=\"petrol\"] {");
    let dark = block(&css, "[data-theme=\"petrol\"][data-mode=\"dark\"] {");
    theme.push_str(&format!(":root {{{base}{light}}}\n"));
    theme.push_str(&format!(
        "@media (prefers-color-scheme: dark) {{\n:root {{{dark}}}\n}}\n"
    ));

    let fonts = out.join("fonts");
    fs::create_dir_all(&fonts).expect("local/gen/fonts");
    write_if_changed(&out.join("theme.css"), theme.as_bytes());

    let vendor = ui.join("vendor/fonts");
    println!("cargo:rerun-if-changed={}", vendor.display());
    for entry in fs::read_dir(&vendor).expect("ui/vendor/fonts").flatten() {
        let name = entry.file_name();
        let name = name.to_string_lossy();
        if name.ends_with(".woff2") || name.starts_with("LICENSE") {
            copy_if_changed(&entry.path(), &fonts.join(name.as_ref()));
        }
    }
    let logo = ui.join("logo.png");
    println!("cargo:rerun-if-changed={}", logo.display());
    copy_if_changed(&logo, &out.join("logo.png"));
}

fn block(css: &str, opening: &str) -> String {
    let start = css
        .lines()
        .scan(0usize, |offset, line| {
            let at = *offset;
            *offset += line.len() + 1;
            Some((at, line))
        })
        .find(|(_, line)| line.trim_end() == opening)
        .map(|(at, _)| at + opening.len())
        .unwrap_or_else(|| panic!("{TOKENS} has no `{opening}` block"));
    format!("{}\n", &css[start..start + closing(&css[start..], opening)])
}

fn blocks(css: &str, opening: &str) -> Vec<String> {
    let mut found = Vec::new();
    let mut rest = css;
    while let Some(at) = rest.find(opening) {
        let body = &rest[at + opening.len()..];
        let end = closing(body, opening);
        found.push(format!("{}\n", &body[..end]));
        rest = &body[end..];
    }
    found
}

fn closing(body: &str, opening: &str) -> usize {
    body.find("\n}")
        .unwrap_or_else(|| panic!("a `{opening}` block of {TOKENS} is not closed"))
}

fn copy_if_changed(from: &Path, to: &Path) {
    let body = fs::read(from).unwrap_or_else(|e| panic!("{}: {e}", from.display()));
    write_if_changed(to, &body);
}

// An unchanged file keeps its modification time, so the embedded assets are not rebuilt for nothing.
fn write_if_changed(file: &Path, body: &[u8]) {
    if fs::read(file).is_ok_and(|current| current == body) {
        return;
    }
    fs::write(file, body).unwrap_or_else(|e| panic!("{}: {e}", file.display()));
}
