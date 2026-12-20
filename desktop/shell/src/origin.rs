use arbetern_core::{Forwarded, PageRequest, PageResponse};
use tauri::{
    AppHandle, UriSchemeContext, UriSchemeResponder, Wry,
    http::{Request, Response, header::HeaderValue},
};

use crate::{bridge, hub::lock, windows};

/// Answers every request of a console window: the page's files, the API and the bridge.
pub fn handle(
    context: UriSchemeContext<'_, Wry>,
    request: Request<Vec<u8>>,
    responder: UriSchemeResponder,
) {
    let app = context.app_handle().clone();
    let label = context.webview_label().to_owned();
    tauri::async_runtime::spawn(async move {
        let answer = answer(&app, &label, request).await;
        responder.respond(response(answer));
    });
}

async fn answer(app: &AppHandle, label: &str, request: Request<Vec<u8>>) -> PageResponse {
    let Some(conn) = windows::conn_of(app, label) else {
        return PageResponse::error(404, "this window has no console");
    };
    let (parts, body) = request.into_parts();
    let authority = parts
        .uri
        .authority()
        .map(|a| a.as_str())
        .unwrap_or_default();
    if !authority.eq_ignore_ascii_case(&conn.authority()) {
        return PageResponse::error(404, "not this window's console");
    }
    let mut page = PageRequest {
        method: parts.method.as_str().to_owned(),
        path: parts.uri.path().to_owned(),
        query: parts.uri.query().map(str::to_owned),
        headers: parts
            .headers
            .iter()
            .filter_map(|(name, value)| {
                Some((name.as_str().to_owned(), value.to_str().ok()?.to_owned()))
            })
            .collect(),
        body,
    };

    let conditional = page
        .headers
        .iter()
        .any(|(name, _)| name.eq_ignore_ascii_case("if-none-match"));
    let file =
        page.method == "GET" && (page.path.starts_with("/ui/") || page.path == "/favicon.svg");
    let key = (file && !conditional).then(|| match &page.query {
        Some(query) => format!("{}?{query}", page.path),
        None => page.path.clone(),
    });
    if let Some(tag) = key.as_ref().and_then(|key| lock(&conn.assets).tag(key)) {
        page.headers.push(("if-none-match".to_owned(), tag));
    }

    let answer = match conn.client.forward(page).await {
        Forwarded::Response(answer) => answer,
        Forwarded::Bridge { name, request } => {
            return bridge::handle(app, label, &conn, &name, request).await;
        }
    };
    let Some(key) = key else { return answer };
    let mut assets = lock(&conn.assets);
    match answer.status {
        304 => assets.get(&key).unwrap_or(answer),
        200 => {
            if let Some((_, tag)) = answer
                .headers
                .iter()
                .find(|(name, _)| name.eq_ignore_ascii_case("etag"))
            {
                assets.keep(key, tag.clone(), &answer);
            }
            answer
        }
        _ => answer,
    }
}

fn response(answer: PageResponse) -> Response<Vec<u8>> {
    let mut response = Response::new(answer.body);
    *response.status_mut() = answer.status.try_into().unwrap_or_default();
    for (name, value) in answer.headers {
        if let (Ok(name), Ok(value)) = (
            name.parse::<tauri::http::HeaderName>(),
            HeaderValue::from_str(&value),
        ) {
            response.headers_mut().append(name, value);
        }
    }
    response
}
