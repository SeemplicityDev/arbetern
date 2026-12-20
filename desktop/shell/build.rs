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

const FONT_PREFIX: &str = "/ui/vendor/fonts/";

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

fn console_theme(ui: &Path, out: &Path) {
    let sheet = ui.join("app.css");
    println!("cargo:rerun-if-changed={}", sheet.display());
    let css = fs::read_to_string(&sheet).expect("ui/app.css");

    let mut theme = String::from("/* Generated from ui/app.css by build.rs. */\n");
    for line in css.lines().filter(|line| line.starts_with("@font-face")) {
        theme.push_str(&line.replace(FONT_PREFIX, "fonts/"));
        theme.push('\n');
    }
    let dark = block(&css, ":root {");
    let light = block(&css, "html[data-theme=\"light\"] {");
    theme.push_str(&format!(":root {{{dark}}}\n"));
    theme.push_str(&format!(
        "@media (prefers-color-scheme: light) {{\n:root {{{light}}}\n}}\n"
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
        .unwrap_or_else(|| panic!("ui/app.css has no `{opening}` block"));
    let end = css[start..]
        .find("\n}")
        .unwrap_or_else(|| panic!("the `{opening}` block of ui/app.css is not closed"));
    format!("{}\n", &css[start..start + end])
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
