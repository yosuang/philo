use std::time::Duration;

use futures_util::{SinkExt, StreamExt};
use nsh_core::prelude::*;
use serde_json::{Value, json};
use tokio::net::TcpStream;
use tokio::sync::mpsc::{UnboundedReceiver, UnboundedSender};
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::http::HeaderValue;
use tokio_tungstenite::{connect_async, tungstenite::Message as WsMessage};

use crate::model::{
    Agent, AgentWriteRequest, Approval, BusinessEventEnvelope, CreateModelEndpointRequest,
    CreateTimerRequest, DiscoveredModel, EventsReplay, HandsCatalog, Health, MemoryFile,
    ModelEndpoint, PostMessageResponse, RoleBinding, ScoredMemoryChunk, Session, SessionSnapshot,
    Timer, WsFrame, endpoint, endpoint_query, events_url, explain_http, parse_json, parse_list,
    parse_nested, parse_snapshot,
};

#[derive(Clone, Debug)]
pub enum WsCmd {
    Subscribe(String),
}

#[derive(Clone, Debug)]
pub enum WsEvent {
    Open,
    Closed(String),
    Frame(WsFrame),
}

pub async fn health(base: &str, auth_token: &str) -> Result<Health, String> {
    let value = get_json(&endpoint(base, "/v1/health")?, auth_token).await?;
    serde_json::from_value(value).map_err(|err| format!("could not decode health: {err}"))
}

pub async fn get_hands(base: &str, auth_token: &str) -> Result<HandsCatalog, String> {
    let value = get_json(&endpoint(base, "/v1/hands")?, auth_token).await?;
    serde_json::from_value(value).map_err(|err| format!("could not decode hands: {err}"))
}

pub async fn put_secret(
    base: &str,
    auth_token: &str,
    secret_id: &str,
    secret_value: &str,
) -> Result<(), String> {
    let _ = send_json(
        "PUT",
        &endpoint(base, &format!("/v1/secrets/{secret_id}"))?,
        auth_token,
        json!({ "value": secret_value }),
    )
    .await?;
    Ok(())
}

pub async fn list_model_endpoints(
    base: &str,
    auth_token: &str,
) -> Result<Vec<ModelEndpoint>, String> {
    let value = get_json(&endpoint(base, "/v1/model-endpoints")?, auth_token).await?;
    parse_list(&value, "endpoints")
}

pub async fn create_model_endpoint(
    base: &str,
    auth_token: &str,
    req: &CreateModelEndpointRequest,
) -> Result<ModelEndpoint, String> {
    let body = serde_json::to_value(req).map_err(|err| err.to_string())?;
    let value = send_json(
        "POST",
        &endpoint(base, "/v1/model-endpoints")?,
        auth_token,
        body,
    )
    .await?;
    parse_nested(&value, "endpoint")
}

pub async fn delete_model_endpoint(
    base: &str,
    auth_token: &str,
    endpoint_id: &str,
) -> Result<(), String> {
    let (status, text) = request(
        "DELETE",
        &endpoint(base, &format!("/v1/model-endpoints/{endpoint_id}"))?,
        auth_token,
        None,
    )
    .await?;
    if !(200..300).contains(&status) {
        return Err(explain_http(status, &text));
    }
    Ok(())
}

pub async fn list_endpoint_models(
    base: &str,
    auth_token: &str,
    endpoint_id: &str,
) -> Result<Vec<DiscoveredModel>, String> {
    let value = get_json(
        &endpoint(base, &format!("/v1/model-endpoints/{endpoint_id}/models"))?,
        auth_token,
    )
    .await?;
    parse_list(&value, "models")
}

pub async fn get_role_bindings(base: &str, auth_token: &str) -> Result<Vec<RoleBinding>, String> {
    let value = get_json(&endpoint(base, "/v1/role-bindings")?, auth_token).await?;
    parse_list(&value, "bindings")
}

pub async fn put_role_binding(
    base: &str,
    auth_token: &str,
    role: &str,
    endpoint_id: &str,
    model_id: &str,
) -> Result<RoleBinding, String> {
    let value = send_json(
        "PUT",
        &endpoint(base, &format!("/v1/role-bindings/{role}"))?,
        auth_token,
        json!({
            "endpointId": endpoint_id,
            "modelId": model_id,
        }),
    )
    .await?;
    parse_nested(&value, "binding")
}

pub async fn list_agents(base: &str, auth_token: &str) -> Result<Vec<Agent>, String> {
    let value = get_json(&endpoint(base, "/v1/agents")?, auth_token).await?;
    parse_list(&value, "agents")
}

pub async fn create_agent(
    base: &str,
    auth_token: &str,
    req: &AgentWriteRequest,
) -> Result<Agent, String> {
    let body = serde_json::to_value(req).map_err(|err| err.to_string())?;
    let value = send_json("POST", &endpoint(base, "/v1/agents")?, auth_token, body).await?;
    let agent: Agent = parse_nested(&value, "agent")?;
    if agent.id.is_empty() {
        return Err("server returned agent without id".to_owned());
    }
    Ok(agent)
}

pub async fn patch_agent(
    base: &str,
    auth_token: &str,
    id: &str,
    req: &AgentWriteRequest,
) -> Result<Agent, String> {
    let body = serde_json::to_value(req).map_err(|err| err.to_string())?;
    let value = send_json(
        "PATCH",
        &endpoint(base, &format!("/v1/agents/{id}"))?,
        auth_token,
        body,
    )
    .await?;
    let agent: Agent = parse_nested(&value, "agent")?;
    if agent.id.is_empty() {
        return Err("server returned agent without id".to_owned());
    }
    Ok(agent)
}

pub async fn open_conversation(
    base: &str,
    auth_token: &str,
    agent_id: &str,
) -> Result<Session, String> {
    let value = send_json(
        "POST",
        &endpoint(base, &format!("/v1/agents/{agent_id}/conversation"))?,
        auth_token,
        json!({}),
    )
    .await?;
    let session: Session = parse_nested(&value, "session")?;
    if session.id.is_empty() {
        return Err("server returned session without id".to_owned());
    }
    Ok(session)
}

pub async fn get_session(
    base: &str,
    auth_token: &str,
    session_id: &str,
) -> Result<Session, String> {
    let value = get_json(
        &endpoint(base, &format!("/v1/sessions/{session_id}"))?,
        auth_token,
    )
    .await?;
    parse_nested(&value, "session")
}

pub async fn post_message(
    base: &str,
    auth_token: &str,
    session_id: &str,
    content: &str,
    idempotency_key: &str,
) -> Result<PostMessageResponse, String> {
    let value = send_json_headers(
        "POST",
        &endpoint(base, &format!("/v1/sessions/{session_id}/messages"))?,
        auth_token,
        json!({ "content": content }),
        &[("Idempotency-Key", idempotency_key)],
    )
    .await?;
    serde_json::from_value(value).map_err(|err| format!("could not decode message reply: {err}"))
}

pub async fn cancel_session(
    base: &str,
    auth_token: &str,
    session_id: &str,
) -> Result<bool, String> {
    let value = send_json(
        "POST",
        &endpoint(base, &format!("/v1/sessions/{session_id}/cancel"))?,
        auth_token,
        json!({}),
    )
    .await?;
    Ok(value
        .get("canceled")
        .and_then(Value::as_bool)
        .unwrap_or(false))
}

pub async fn compact_session(
    base: &str,
    auth_token: &str,
    session_id: &str,
    keep_recent_turns: Option<i32>,
) -> Result<bool, String> {
    let payload = match keep_recent_turns {
        Some(turns) => json!({ "keepRecentTurns": turns }),
        None => json!({}),
    };
    let value = send_json(
        "POST",
        &endpoint(base, &format!("/v1/sessions/{session_id}/compact"))?,
        auth_token,
        payload,
    )
    .await?;
    Ok(value
        .get("compacted")
        .and_then(Value::as_bool)
        .unwrap_or(false))
}

pub async fn get_snapshot(
    base: &str,
    auth_token: &str,
    session_id: &str,
) -> Result<SessionSnapshot, String> {
    let value = get_json(
        &endpoint(base, &format!("/v1/sessions/{session_id}/snapshot"))?,
        auth_token,
    )
    .await?;
    parse_snapshot(&value)
}

pub async fn list_session_events(
    base: &str,
    auth_token: &str,
    session_id: &str,
    after: i64,
) -> Result<EventsReplay, String> {
    let after_str = after.to_string();
    let url = endpoint_query(
        base,
        &format!("/v1/sessions/{session_id}/events"),
        &[("after", &after_str)],
    )?;
    let (status, text) = request("GET", &url, auth_token, None).await?;
    let value = parse_json(&text)?;
    if status == 410 || status == 400 {
        if let Some(snap) = value.get("snapshot") {
            return Ok(EventsReplay::Expired(parse_snapshot(snap)?));
        }
        return Err(explain_http(status, &text));
    }
    if !(200..300).contains(&status) {
        return Err(explain_http(status, &text));
    }
    let events: Vec<BusinessEventEnvelope> = parse_list(&value, "events")?;
    let high_water = value
        .get("highWater")
        .and_then(Value::as_i64)
        .unwrap_or_else(|| events.last().map(|ev| ev.cursor).unwrap_or(after));
    Ok(EventsReplay::Events { events, high_water })
}

pub async fn list_approvals(
    base: &str,
    auth_token: &str,
    session_id: &str,
) -> Result<Vec<Approval>, String> {
    let value = get_json(
        &endpoint(base, &format!("/v1/sessions/{session_id}/approvals"))?,
        auth_token,
    )
    .await?;
    parse_list(&value, "approvals")
}

pub async fn decide_approval(
    base: &str,
    auth_token: &str,
    approval_id: &str,
    decision: &str,
) -> Result<Approval, String> {
    let value = send_json(
        "POST",
        &endpoint(base, &format!("/v1/approvals/{approval_id}/decision"))?,
        auth_token,
        json!({ "decision": decision }),
    )
    .await?;
    let approval: Approval = parse_nested(&value, "approval")?;
    if approval.id.is_empty() {
        return Err("server returned approval without id".to_owned());
    }
    Ok(approval)
}

pub async fn list_timers(
    base: &str,
    auth_token: &str,
    session_id: &str,
) -> Result<Vec<Timer>, String> {
    let value = get_json(
        &endpoint(base, &format!("/v1/sessions/{session_id}/timers"))?,
        auth_token,
    )
    .await?;
    parse_list(&value, "timers")
}

pub async fn create_timer(
    base: &str,
    auth_token: &str,
    session_id: &str,
    req: &CreateTimerRequest,
) -> Result<Timer, String> {
    let body = serde_json::to_value(req).map_err(|err| err.to_string())?;
    let value = send_json(
        "POST",
        &endpoint(base, &format!("/v1/sessions/{session_id}/timers"))?,
        auth_token,
        body,
    )
    .await?;
    parse_nested(&value, "timer")
}

pub async fn delete_timer(base: &str, auth_token: &str, timer_id: &str) -> Result<(), String> {
    let (status, text) = request(
        "DELETE",
        &endpoint(base, &format!("/v1/timers/{timer_id}"))?,
        auth_token,
        None,
    )
    .await?;
    if !(200..300).contains(&status) {
        return Err(explain_http(status, &text));
    }
    Ok(())
}

pub async fn list_memories(
    base: &str,
    auth_token: &str,
    agent_id: &str,
    layer: Option<&str>,
) -> Result<Vec<MemoryFile>, String> {
    let url = match layer.map(str::trim).filter(|s| !s.is_empty()) {
        Some(layer) => endpoint_query(
            base,
            &format!("/v1/agents/{agent_id}/memories"),
            &[("layer", layer)],
        )?,
        None => endpoint(base, &format!("/v1/agents/{agent_id}/memories"))?,
    };
    let value = get_json(&url, auth_token).await?;
    parse_list(&value, "files")
}

pub async fn put_memory(
    base: &str,
    auth_token: &str,
    agent_id: &str,
    path: &str,
    layer: &str,
    content: &str,
) -> Result<MemoryFile, String> {
    let value = send_json(
        "PUT",
        &endpoint(base, &format!("/v1/agents/{agent_id}/memories"))?,
        auth_token,
        json!({
            "path": path,
            "layer": layer,
            "content": content,
        }),
    )
    .await?;
    serde_json::from_value(value).map_err(|err| format!("could not decode memory file: {err}"))
}

pub async fn search_memories(
    base: &str,
    auth_token: &str,
    agent_id: &str,
    query: &str,
    limit: usize,
) -> Result<Vec<ScoredMemoryChunk>, String> {
    let value = send_json(
        "POST",
        &endpoint(base, &format!("/v1/agents/{agent_id}/memories/search"))?,
        auth_token,
        json!({
            "query": query,
            "limit": limit,
        }),
    )
    .await?;
    parse_list(&value, "results")
}

pub fn drive_socket(
    base: String,
    auth_token: String,
    mut commands: UnboundedReceiver<WsCmd>,
    events: UnboundedSender<WsEvent>,
) {
    let _join = background(async move {
        let url = match events_url(&base) {
            Ok(url) => url,
            Err(err) => {
                let _ = events.send(WsEvent::Closed(err));
                return;
            }
        };
        let mut pending = None;
        let request = match url.into_client_request() {
            Ok(mut req) => {
                let token = auth_token.trim();
                if !token.is_empty()
                    && let Ok(value) = HeaderValue::from_str(&format!("Bearer {token}"))
                {
                    req.headers_mut().insert("Authorization", value);
                }
                req
            }
            Err(err) => {
                let _ = events.send(WsEvent::Closed(err.to_string()));
                return;
            }
        };
        let connect = tokio::time::timeout(Duration::from_secs(10), connect_async(request));
        tokio::pin!(connect);
        let socket = loop {
            tokio::select! {
                cmd = commands.recv() => {
                    match cmd {
                        Some(WsCmd::Subscribe(id)) => pending = Some(id),
                        None => {
                            let _ = events.send(WsEvent::Closed("stopped".to_owned()));
                            return;
                        }
                    }
                }
                result = &mut connect => {
                    match result {
                        Ok(Ok((socket, _))) => break socket,
                        Ok(Err(err)) => {
                            let _ = events.send(WsEvent::Closed(err.to_string()));
                            return;
                        }
                        Err(_) => {
                            let _ = events.send(WsEvent::Closed("timed out connecting".to_owned()));
                            return;
                        }
                    }
                }
            }
        };
        let _ = events.send(WsEvent::Open);
        let (mut write, mut read) = socket.split();
        let (out_tx, mut out_rx) = tokio::sync::mpsc::unbounded_channel();
        if let Some(id) = pending {
            let _ = out_tx.send(text_message(&subscribe_body(&id)));
        }
        loop {
            tokio::select! {
                cmd = commands.recv() => {
                    match cmd {
                        Some(WsCmd::Subscribe(id)) => {
                            let _ = out_tx.send(text_message(&subscribe_body(&id)));
                        }
                        None => {
                            let _ = events.send(WsEvent::Closed("stopped".to_owned()));
                            return;
                        }
                    }
                }
                outgoing = out_rx.recv() => {
                    match outgoing {
                        Some(message) => {
                            if write.send(message).await.is_err() {
                                let _ = events.send(WsEvent::Closed("socket write failed".to_owned()));
                                return;
                            }
                        }
                        None => return,
                    }
                }
                incoming = read.next() => {
                    match incoming {
                        Some(Ok(WsMessage::Ping(payload))) => {
                            let _ = out_tx.send(WsMessage::Pong(payload));
                        }
                        Some(Ok(other)) => {
                            if let Some(closed) = take_ws_message(other, &events) {
                                let _ = events.send(WsEvent::Closed(closed));
                                return;
                            }
                        }
                        Some(Err(err)) => {
                            let _ = events.send(WsEvent::Closed(err.to_string()));
                            return;
                        }
                        None => {
                            let _ = events.send(WsEvent::Closed("connection closed".to_owned()));
                            return;
                        }
                    }
                }
            }
        }
    });
}

fn subscribe_body(session_id: &str) -> String {
    json!({ "type": "subscribe", "sessionId": session_id }).to_string()
}

fn text_message(body: &str) -> WsMessage {
    WsMessage::Text(body.to_owned().into())
}

fn take_ws_message(message: WsMessage, events: &UnboundedSender<WsEvent>) -> Option<String> {
    match message {
        WsMessage::Text(text) => deliver_ws_text(&text, events),
        WsMessage::Binary(bytes) => match String::from_utf8(bytes.to_vec()) {
            Ok(text) => deliver_ws_text(&text, events),
            Err(_) => None,
        },
        WsMessage::Ping(_) | WsMessage::Pong(_) | WsMessage::Frame(_) => None,
        WsMessage::Close(frame) => Some(
            frame
                .map(|item| item.reason.to_string())
                .filter(|reason| !reason.is_empty())
                .unwrap_or_else(|| "connection closed".to_owned()),
        ),
    }
}

fn deliver_ws_text(text: &str, events: &UnboundedSender<WsEvent>) -> Option<String> {
    match WsFrame::parse(text) {
        Ok(frame) => {
            let _ = events.send(WsEvent::Frame(frame));
            None
        }
        Err(err) => {
            log::warn!("ignored websocket frame ({err})");
            None
        }
    }
}

async fn get_json(url: &str, auth_token: &str) -> Result<Value, String> {
    let (status, text) = request("GET", url, auth_token, None).await?;
    if !(200..300).contains(&status) {
        return Err(explain_http(status, &text));
    }
    parse_json(&text)
}

async fn send_json(
    method: &str,
    url: &str,
    auth_token: &str,
    body: Value,
) -> Result<Value, String> {
    send_json_headers(method, url, auth_token, body, &[]).await
}

async fn send_json_headers(
    method: &str,
    url: &str,
    auth_token: &str,
    body: Value,
    headers: &[(&str, &str)],
) -> Result<Value, String> {
    let (status, text) = request(method, url, auth_token, Some((body, headers))).await?;
    if !(200..300).contains(&status) {
        return Err(explain_http(status, &text));
    }
    parse_json(&text)
}

async fn request(
    method: &str,
    url: &str,
    auth_token: &str,
    body: Option<(Value, &[(&str, &str)])>,
) -> Result<(u16, String), String> {
    if try_os().is_some() {
        let mut http = HttpRequest::new(method, url)
            .header("Accept", "application/json")
            .header("Content-Type", "application/json");
        let trimmed = auth_token.trim();
        if !trimmed.is_empty() {
            http = http.header("Authorization", format!("Bearer {trimmed}"));
        }
        if let Some((_, headers)) = &body {
            for (name, value) in *headers {
                http = http.header(*name, *value);
            }
        }
        if let Some((payload, _)) = body {
            http = http.body(payload.to_string());
        }
        let response = fetch(http).await?;
        return Ok((response.status(), response.text()));
    }
    let serialized = body.map(|(payload, headers)| {
        let extra: Vec<(String, String)> = headers
            .iter()
            .map(|(k, v)| ((*k).to_owned(), (*v).to_owned()))
            .collect();
        (payload.to_string(), extra)
    });
    tokio::time::timeout(
        Duration::from_secs(30),
        tcp_http_request(method, url, auth_token, serialized),
    )
    .await
    .map_err(|_| "HTTP request timed out".to_owned())?
}

async fn tcp_http_request(
    method: &str,
    url: &str,
    auth_token: &str,
    body: Option<(String, Vec<(String, String)>)>,
) -> Result<(u16, String), String> {
    let rest = url
        .strip_prefix("http://")
        .ok_or_else(|| "headless transport supports http:// URLs".to_owned())?;
    let (authority, path_and_query) = match rest.find('/') {
        Some(idx) => (&rest[..idx], &rest[idx..]),
        None => (rest, "/"),
    };
    let connect_addr = if authority.starts_with('[') {
        if authority.contains("]:") {
            authority.to_owned()
        } else {
            format!("{authority}:80")
        }
    } else if authority.contains(':') {
        authority.to_owned()
    } else {
        format!("{authority}:80")
    };

    let stream = TcpStream::connect(&connect_addr)
        .await
        .map_err(|err| format!("connect {connect_addr}: {err}"))?;
    let _ = stream.set_nodelay(true);

    let mut req_buf = Vec::with_capacity(512);
    req_buf.extend_from_slice(
        format!(
            "{method} {path_and_query} HTTP/1.1\r\nHost: {authority}\r\nAccept: application/json\r\nConnection: close\r\n"
        )
        .as_bytes(),
    );
    let trimmed_token = auth_token.trim();
    if !trimmed_token.is_empty() {
        req_buf
            .extend_from_slice(format!("Authorization: Bearer {trimmed_token}\r\n").as_bytes());
    }
    if let Some((payload, headers)) = &body {
        for (name, value) in headers {
            req_buf.extend_from_slice(format!("{name}: {value}\r\n").as_bytes());
        }
        req_buf.extend_from_slice(
            format!(
                "Content-Type: application/json\r\nContent-Length: {}\r\n\r\n",
                payload.len()
            )
            .as_bytes(),
        );
        req_buf.extend_from_slice(payload.as_bytes());
    } else {
        req_buf.extend_from_slice(b"\r\n");
    }

    write_all_tcp(&stream, &req_buf).await?;
    let raw = read_all_tcp(&stream).await?;
    parse_raw_http_response(&raw)
}

async fn write_all_tcp(stream: &TcpStream, mut buf: &[u8]) -> Result<(), String> {
    while !buf.is_empty() {
        stream
            .writable()
            .await
            .map_err(|err| format!("socket writable: {err}"))?;
        match stream.try_write(buf) {
            Ok(0) => return Err("socket closed during write".to_owned()),
            Ok(n) => buf = &buf[n..],
            Err(err) if err.kind() == std::io::ErrorKind::WouldBlock => continue,
            Err(err) => return Err(format!("socket write: {err}")),
        }
    }
    Ok(())
}

async fn read_all_tcp(stream: &TcpStream) -> Result<Vec<u8>, String> {
    let mut out = Vec::with_capacity(4096);
    let mut chunk = [0_u8; 16384];
    loop {
        stream
            .readable()
            .await
            .map_err(|err| format!("socket readable: {err}"))?;
        match stream.try_read(&mut chunk) {
            Ok(0) => break,
            Ok(n) => out.extend_from_slice(&chunk[..n]),
            Err(err) if err.kind() == std::io::ErrorKind::WouldBlock => continue,
            Err(err) => return Err(format!("socket read: {err}")),
        }
    }
    Ok(out)
}

fn parse_raw_http_response(raw: &[u8]) -> Result<(u16, String), String> {
    let header_end = raw
        .windows(4)
        .position(|w| w == b"\r\n\r\n")
        .ok_or_else(|| "incomplete HTTP response headers".to_owned())?;
    let header_str = std::str::from_utf8(&raw[..header_end])
        .map_err(|err| format!("invalid HTTP header encoding: {err}"))?;
    let mut lines = header_str.split("\r\n");
    let status_line = lines
        .next()
        .ok_or_else(|| "missing HTTP status line".to_owned())?;
    let status: u16 = status_line
        .split_whitespace()
        .nth(1)
        .ok_or_else(|| format!("malformed HTTP status line: {status_line}"))?
        .parse()
        .map_err(|_| format!("invalid HTTP status code: {status_line}"))?;

    let mut is_chunked = false;
    let mut content_length: Option<usize> = None;
    for line in lines {
        if let Some((name, val)) = line.split_once(':') {
            if name.trim().eq_ignore_ascii_case("transfer-encoding")
                && val.to_ascii_lowercase().contains("chunked")
            {
                is_chunked = true;
            } else if name.trim().eq_ignore_ascii_case("content-length")
                && let Ok(len) = val.trim().parse::<usize>()
            {
                content_length = Some(len);
            }
        }
    }

    let body_raw = &raw[header_end + 4..];
    let decoded = if is_chunked {
        decode_chunked_body(body_raw)?
    } else if let Some(len) = content_length {
        body_raw[..len.min(body_raw.len())].to_vec()
    } else {
        body_raw.to_vec()
    };
    Ok((status, String::from_utf8_lossy(&decoded).into_owned()))
}

fn decode_chunked_body(raw: &[u8]) -> Result<Vec<u8>, String> {
    let mut out = Vec::with_capacity(raw.len());
    let mut pos = 0;
    while pos < raw.len() {
        let line_end = raw[pos..]
            .windows(2)
            .position(|w| w == b"\r\n")
            .ok_or_else(|| "malformed chunked response size line".to_owned())?;
        let size_line = std::str::from_utf8(&raw[pos..pos + line_end])
            .map_err(|_| "invalid chunk size encoding".to_owned())?;
        let hex_part = size_line.split(';').next().unwrap_or("").trim();
        let size = usize::from_str_radix(hex_part, 16)
            .map_err(|_| format!("invalid chunk hex size: {hex_part}"))?;
        pos += line_end + 2;
        if size == 0 {
            break;
        }
        if pos + size > raw.len() {
            return Err("truncated chunked response body".to_owned());
        }
        out.extend_from_slice(&raw[pos..pos + size]);
        pos += size;
        if raw.get(pos..pos + 2) == Some(b"\r\n") {
            pos += 2;
        }
    }
    Ok(out)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn raw_http_parser_handles_chunked_and_content_length_responses() {
        let chunked = b"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nContent-Type: application/json\r\n\r\n7\r\n{\"statu\r\nb\r\ns\":\"ok\"}\n  \r\n0\r\n\r\n";
        let (status, body) = parse_raw_http_response(chunked).unwrap();
        assert_eq!(status, 200);
        let health: Health = serde_json::from_str(&body).unwrap();
        assert!(health.is_ok());

        let fixed = b"HTTP/1.1 410 Gone\r\nContent-Length: 25\r\n\r\n{\"code\":\"cursor_expired\"}trailing";
        let (status410, body410) = parse_raw_http_response(fixed).unwrap();
        assert_eq!(status410, 410);
        assert_eq!(body410, "{\"code\":\"cursor_expired\"}");
    }
}
