use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::Arc;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::time::{Duration, Instant};

use nsh_app_philo::client::{self, WsCmd, WsEvent};
use nsh_app_philo::model::{
    AgentWriteRequest, CreateModelEndpointRequest, CreateTimerRequest, DIALECT_OPENAI_CHAT,
    ROLE_BRAIN_PRIMARY, WsFrame,
};
use nsh_app_philo::store::Store;
use nsh_core::prelude::Owner;
use tokio::net::{TcpListener, TcpStream};
use tokio::sync::mpsc::unbounded_channel;

const TEST_TOKEN: &str = "pr6-live-actor-token";
const TEST_CREDS: &str = "pr6-live-actor-token|desktop-actor|desktop-owner";

struct TempServerGuard {
    child: Child,
    temp_root: PathBuf,
}

impl Drop for TempServerGuard {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
        let _ = std::fs::remove_dir_all(&self.temp_root);
    }
}

fn find_go_binary() -> PathBuf {
    let mise_go = PathBuf::from("/Users/yosuang/.local/share/mise/installs/go/1.27.3/bin/go");
    if mise_go.exists() {
        return mise_go;
    }
    PathBuf::from("go")
}

fn pick_ephemeral_port() -> u16 {
    let listener = std::net::TcpListener::bind("127.0.0.1:0").expect("bind ephemeral port");
    listener.local_addr().expect("local addr").port()
}

async fn spawn_mock_llm_upstream() -> (String, Arc<AtomicUsize>) {
    let listener = TcpListener::bind("127.0.0.1:0")
        .await
        .expect("bind mock llm");
    let addr = listener.local_addr().expect("mock llm addr");
    let completions_count = Arc::new(AtomicUsize::new(0));
    let counter = Arc::clone(&completions_count);

    tokio::spawn(async move {
        loop {
            let Ok((stream, _)) = listener.accept().await else {
                break;
            };
            let turn_counter = Arc::clone(&counter);
            tokio::spawn(async move {
                handle_mock_llm_conn(stream, turn_counter).await;
            });
        }
    });

    (format!("http://127.0.0.1:{}/v1", addr.port()), completions_count)
}

async fn handle_mock_llm_conn(stream: TcpStream, counter: Arc<AtomicUsize>) {
    let mut raw = Vec::with_capacity(4096);
    let mut buf = [0_u8; 8192];
    let header_end = loop {
        if stream.readable().await.is_err() {
            return;
        }
        match stream.try_read(&mut buf) {
            Ok(0) => return,
            Ok(n) => {
                raw.extend_from_slice(&buf[..n]);
                if let Some(pos) = raw.windows(4).position(|w| w == b"\r\n\r\n") {
                    break pos;
                }
            }
            Err(err) if err.kind() == std::io::ErrorKind::WouldBlock => continue,
            Err(_) => return,
        }
    };

    let header_str = String::from_utf8_lossy(&raw[..header_end]).into_owned();
    let request_line = header_str.lines().next().unwrap_or("");
    let content_length = header_str
        .lines()
        .find_map(|line| {
            let (k, v) = line.split_once(':')?;
            if k.trim().eq_ignore_ascii_case("content-length") {
                v.trim().parse::<usize>().ok()
            } else {
                None
            }
        })
        .unwrap_or(0);

    let body_start = header_end + 4;
    while raw.len() < body_start + content_length {
        if stream.readable().await.is_err() {
            return;
        }
        match stream.try_read(&mut buf) {
            Ok(0) => break,
            Ok(n) => raw.extend_from_slice(&buf[..n]),
            Err(err) if err.kind() == std::io::ErrorKind::WouldBlock => continue,
            Err(_) => return,
        }
    }
    let body_str = String::from_utf8_lossy(&raw[body_start..raw.len().min(body_start + content_length)]);

    if request_line.starts_with("GET ") && request_line.contains("/models") {
        let json_body = r#"{"object":"list","data":[{"id":"mock-standard-v1","object":"model","owned_by":"local"}]}"#;
        let resp = format!(
            "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{json_body}",
            json_body.len()
        );
        let _ = write_all(&stream, resp.as_bytes()).await;
        return;
    }

    let n = counter.fetch_add(1, Ordering::SeqCst) + 1;
    let is_timer = body_str.contains("Scheduled timer");
    let is_seed = body_str.contains("seed-msg-");

    let sse_payload = if is_seed {
        format!(
            "data: {{\"id\":\"cmpl-{n}\",\"object\":\"chat.completion.chunk\",\"model\":\"mock-standard-v1\",\"choices\":[{{\"index\":0,\"delta\":{{\"content\":\"Seeded assistant reply number {n} stored cleanly on philo-server.\"}}}}]}}\n\n\
             data: {{\"id\":\"cmpl-{n}\",\"object\":\"chat.completion.chunk\",\"model\":\"mock-standard-v1\",\"choices\":[{{\"index\":0,\"delta\":{{}},\"finish_reason\":\"stop\"}}]}}\n\n\
             data: [DONE]\n\n"
        )
    } else if is_timer {
        format!(
            "data: {{\"id\":\"cmpl-{n}\",\"object\":\"chat.completion.chunk\",\"model\":\"mock-standard-v1\",\"choices\":[{{\"index\":0,\"delta\":{{\"content\":\"Offline timer wake processed while desktop was closed.\"}}}}]}}\n\n\
             data: {{\"id\":\"cmpl-{n}\",\"object\":\"chat.completion.chunk\",\"model\":\"mock-standard-v1\",\"choices\":[{{\"index\":0,\"delta\":{{}},\"finish_reason\":\"stop\"}}]}}\n\n\
             data: [DONE]\n\n"
        )
    } else {
        format!(
            "data: {{\"id\":\"cmpl-{n}\",\"object\":\"chat.completion.chunk\",\"model\":\"mock-standard-v1\",\"choices\":[{{\"index\":0,\"delta\":{{\"reasoning_content\":\"Analyzing user request. \"}}}}]}}\n\n\
             data: {{\"id\":\"cmpl-{n}\",\"object\":\"chat.completion.chunk\",\"model\":\"mock-standard-v1\",\"choices\":[{{\"index\":0,\"delta\":{{\"content\":\"Live streaming \"}}}}]}}\n\n\
             data: {{\"id\":\"cmpl-{n}\",\"object\":\"chat.completion.chunk\",\"model\":\"mock-standard-v1\",\"choices\":[{{\"index\":0,\"delta\":{{\"content\":\"reply #{n} from philo-server.\"}}}}]}}\n\n\
             data: {{\"id\":\"cmpl-{n}\",\"object\":\"chat.completion.chunk\",\"model\":\"mock-standard-v1\",\"choices\":[{{\"index\":0,\"delta\":{{}},\"finish_reason\":\"stop\"}}]}}\n\n\
             data: [DONE]\n\n"
        )
    };

    let headers = format!(
        "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nCache-Control: no-cache\r\nConnection: close\r\nContent-Length: {}\r\n\r\n",
        sse_payload.len()
    );
    let _ = write_all(&stream, headers.as_bytes()).await;
    let _ = write_all(&stream, sse_payload.as_bytes()).await;
}

async fn write_all(stream: &TcpStream, mut data: &[u8]) -> Result<(), ()> {
    while !data.is_empty() {
        stream.writable().await.map_err(|_| ())?;
        match stream.try_write(data) {
            Ok(0) => return Err(()),
            Ok(n) => data = &data[n..],
            Err(err) if err.kind() == std::io::ErrorKind::WouldBlock => continue,
            Err(_) => return Err(()),
        }
    }
    Ok(())
}

async fn build_and_spawn_philo_server() -> (String, PathBuf, TempServerGuard) {
    let manifest_dir = PathBuf::from(env!("CARGO_MANIFEST_DIR"));
    let repo_root = manifest_dir.parent().expect("repo root");
    let server_dir = repo_root.join("server");

    let unique = format!(
        "philo-pr6-live-{}-{}",
        std::process::id(),
        Instant::now().elapsed().as_nanos()
    );
    let temp_root = std::env::temp_dir().join(unique);
    let server_data_dir = temp_root.join("server-data");
    let client_local_dir = temp_root.join("client-local");
    std::fs::create_dir_all(&server_data_dir).expect("create server data dir");
    std::fs::create_dir_all(&client_local_dir).expect("create client local dir");

    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        std::fs::set_permissions(&server_data_dir, std::fs::Permissions::from_mode(0o700))
            .expect("chmod 700 server data dir");
    }

    let bin_path = temp_root.join("philo-server");
    let go_bin = find_go_binary();
    let status = Command::new(&go_bin)
        .current_dir(&server_dir)
        .args(["build", "-o"])
        .arg(&bin_path)
        .arg(".")
        .status()
        .expect("build philo-server");
    assert!(status.success(), "go build philo-server failed");

    let port = pick_ephemeral_port();
    let addr = format!("127.0.0.1:{port}");
    let base_url = format!("http://{addr}");

    let child = Command::new(&bin_path)
        .current_dir(&client_local_dir)
        .env("PHILO_DATA_DIR", &server_data_dir)
        .env("PHILO_HTTP_ADDR", &addr)
        .env("PHILO_AUTH_CREDENTIALS", TEST_CREDS)
        .env_remove("PHILO_DATABASE_URL")
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()
        .expect("spawn philo-server");

    let guard = TempServerGuard { child, temp_root };

    let deadline = Instant::now() + Duration::from_secs(15);
    loop {
        if let Ok(h) = client::health(&base_url, TEST_TOKEN).await
            && h.is_ok()
        {
            break;
        }
        assert!(
            Instant::now() < deadline,
            "timed out waiting for philo-server /v1/health"
        );
        tokio::time::sleep(Duration::from_millis(40)).await;
    }

    (base_url, client_local_dir, guard)
}

fn count_files_in_dir(dir: &Path) -> usize {
    std::fs::read_dir(dir)
        .expect("read client dir")
        .count()
}

#[tokio::test]
async fn live_server_streaming_offline_timer_reconnect_and_200_message_snapshot_perf() {
    let (mock_llm_url, _llm_turns) = spawn_mock_llm_upstream().await;
    let (server_url, client_local_dir, _guard) = build_and_spawn_philo_server().await;

    let local_set = tokio::task::LocalSet::new();
    local_set
        .run_until(async move {
            let reactive_rt = nsh_core::element::reactive::Runtime::default();
            let _entered = reactive_rt.enter();

            client::put_secret(&server_url, TEST_TOKEN, "ep-local-key", "mock-secret-key")
                .await
                .expect("put_secret");
            let endpoint = client::create_model_endpoint(
                &server_url,
                TEST_TOKEN,
                &CreateModelEndpointRequest {
                    id: "local-upstream".to_owned(),
                    label: "Local Standard Endpoint".to_owned(),
                    dialect: DIALECT_OPENAI_CHAT.to_owned(),
                    base_url: mock_llm_url,
                    api_key_secret_id: "ep-local-key".to_owned(),
                    session_header_name: "X-Philo-Session".to_owned(),
                    allow_plain_http: true,
                },
            )
            .await
            .expect("create_model_endpoint");
            assert_eq!(endpoint.id, "local-upstream");

            let discovered =
                client::list_endpoint_models(&server_url, TEST_TOKEN, &endpoint.id)
                    .await
                    .expect("list_endpoint_models");
            assert!(!discovered.is_empty());
            assert_eq!(discovered[0].id, "mock-standard-v1");

            let binding = client::put_role_binding(
                &server_url,
                TEST_TOKEN,
                ROLE_BRAIN_PRIMARY,
                &endpoint.id,
                &discovered[0].id,
            )
            .await
            .expect("put_role_binding");
            assert_eq!(binding.role, ROLE_BRAIN_PRIMARY);

            let hands = client::get_hands(&server_url, TEST_TOKEN)
                .await
                .expect("get_hands");
            assert!(!hands.sandbox_drivers.is_empty());
            assert!(!hands.coding_drivers.is_empty());

            let agent = client::create_agent(
                &server_url,
                TEST_TOKEN,
                &AgentWriteRequest {
                    name: "Atlas".to_owned(),
                    instructions: "Be concise and helpful.".to_owned(),
                    default_model_id: String::new(),
                    sandbox_driver: "none".to_owned(),
                    coding_driver: "disabled".to_owned(),
                },
            )
            .await
            .expect("create_agent");

            let session = client::open_conversation(&server_url, TEST_TOKEN, &agent.id)
                .await
                .expect("open_conversation");

            let (cmd_tx, cmd_rx) = unbounded_channel();
            let (ev_tx, mut ev_rx) = unbounded_channel();
            let _ = cmd_tx.send(WsCmd::Subscribe(session.id.clone()));
            client::drive_socket(server_url.clone(), TEST_TOKEN.to_owned(), cmd_rx, ev_tx);

            let sub_deadline = Instant::now() + Duration::from_secs(5);
            let mut subscribed = false;
            while Instant::now() < sub_deadline {
                let ev = tokio::time::timeout(Duration::from_secs(2), ev_rx.recv())
                    .await
                    .expect("ws event timeout")
                    .expect("ws channel open");
                if let WsEvent::Frame(WsFrame::Subscribed { ref session_id }) = ev
                    && session_id == &session.id
                {
                    subscribed = true;
                    break;
                }
            }
            assert!(subscribed, "did not receive subscribed ack on /v1/events");

            let store = Owner::detached().run(|| Store::new_unstarted(&server_url, TEST_TOKEN));
            store.supervise();
            store.refresh_all_async().await;
            assert_eq!(store.connection_badge(), "Local server");
            assert_eq!(store.selected_session.get().as_deref(), Some(session.id.as_str()));

            let posted = client::post_message(
                &server_url,
                TEST_TOKEN,
                &session.id,
                "Hello live server!",
                "idem-live-1",
            )
            .await
            .expect("post_message");
            assert_eq!(posted.message.role, "user");

            let mut saw_text_delta = false;
            let mut saw_thinking_delta = false;
            let mut saw_completed = false;
            let stream_deadline = Instant::now() + Duration::from_secs(8);
            while Instant::now() < stream_deadline && !saw_completed {
                if let Ok(Some(ev)) =
                    tokio::time::timeout(Duration::from_millis(250), ev_rx.recv()).await
                {
                    match ev {
                        WsEvent::Frame(WsFrame::MessageDelta {
                            text_delta,
                            thinking_delta,
                            ..
                        }) => {
                            if !text_delta.is_empty() {
                                saw_text_delta = true;
                            }
                            if !thinking_delta.is_empty() {
                                saw_thinking_delta = true;
                            }
                        }
                        WsEvent::Frame(WsFrame::Message { kind, message, .. })
                            if kind == "message.completed" && message.role == "assistant" =>
                        {
                            assert!(
                                message
                                    .display_text()
                                    .contains("Live streaming reply #1 from philo-server.")
                            );
                            saw_completed = true;
                        }
                        _ => {}
                    }
                }
            }
            assert!(saw_text_delta, "expected live textDelta frames over /v1/events");
            assert!(
                saw_thinking_delta,
                "expected live thinkingDelta frames over /v1/events"
            );
            assert!(saw_completed, "expected durable message.completed over /v1/events");
            drop(cmd_tx);

            let sync_deadline = Instant::now() + Duration::from_secs(5);
            while Instant::now() < sync_deadline {
                if store.messages.with(|m| m.len() >= 2) && !store.streaming() {
                    break;
                }
                tokio::time::sleep(Duration::from_millis(25)).await;
            }
            assert_eq!(store.messages.get().len(), 2);
            let cursor_before_offline = store.business_high_water.get();
            assert!(cursor_before_offline >= 2);

            store.disconnect_events();
            assert_eq!(store.connection_badge(), "Disconnected");

            let created_timer = client::create_timer(
                &server_url,
                TEST_TOKEN,
                &session.id,
                &CreateTimerRequest {
                    name: "offline-wake".to_owned(),
                    cron_expr: String::new(),
                    delay_seconds: 1,
                    prompt: "Summarize status while client is offline.".to_owned(),
                },
            )
            .await
            .expect("create_timer");
            assert_eq!(created_timer.name, "offline-wake");

            let timer_deadline = Instant::now() + Duration::from_secs(8);
            loop {
                let snap = client::get_snapshot(&server_url, TEST_TOKEN, &session.id)
                    .await
                    .expect("poll server snapshot for offline timer completion");
                let has_timer_reply = snap.messages.iter().any(|m| {
                    m.role == "assistant"
                        && m.display_text()
                            .contains("Offline timer wake processed while desktop was closed.")
                });
                if has_timer_reply {
                    break;
                }
                assert!(
                    Instant::now() < timer_deadline,
                    "timed out waiting for server timer turn while client was offline"
                );
                tokio::time::sleep(Duration::from_millis(80)).await;
            }

            assert_eq!(store.messages.get().len(), 2);
            assert_eq!(count_files_in_dir(&client_local_dir), 0);

            store.reconnect_events();
            let reconnect_deadline = Instant::now() + Duration::from_secs(8);
            loop {
                let synced = store.messages.with(|msgs| {
                    let saw_wake = msgs
                        .iter()
                        .any(|m| m.display_text().contains("Scheduled timer"));
                    let saw_reply = msgs.iter().any(|m| {
                        m.role == "assistant"
                            && m.display_text()
                                .contains("Offline timer wake processed while desktop was closed.")
                    });
                    saw_wake && saw_reply
                });
                if synced {
                    break;
                }
                assert!(
                    Instant::now() < reconnect_deadline,
                    "timed out waiting for Store to catch up offline timer wake on reconnect"
                );
                tokio::time::sleep(Duration::from_millis(40)).await;
            }
            assert!(store.business_high_water.get() > cursor_before_offline);
            assert_eq!(
                count_files_in_dir(&client_local_dir),
                0,
                "pure remote client must write zero local session files"
            );

            let patched_agent = client::patch_agent(
                &server_url,
                TEST_TOKEN,
                &agent.id,
                &AgentWriteRequest {
                    name: "Atlas Prime".to_owned(),
                    instructions: "Be concise, accurate, and direct.".to_owned(),
                    default_model_id: String::new(),
                    sandbox_driver: "none".to_owned(),
                    coding_driver: "disabled".to_owned(),
                },
            )
            .await
            .expect("patch_agent");
            assert_eq!(patched_agent.name, "Atlas Prime");

            let saved_mem = client::put_memory(
                &server_url,
                TEST_TOKEN,
                &agent.id,
                "/memories/preferences.md",
                "semantic",
                "Operator prefers dark roast coffee and concise Rust diffs.",
            )
            .await
            .expect("put_memory");
            assert_eq!(saved_mem.path, "/memories/preferences.md");

            let listed_mems = client::list_memories(&server_url, TEST_TOKEN, &agent.id, None)
                .await
                .expect("list_memories");
            assert_eq!(listed_mems.len(), 1);

            let mem_hits =
                client::search_memories(&server_url, TEST_TOKEN, &agent.id, "coffee", 5)
                    .await
                    .expect("search_memories");
            assert!(!mem_hits.is_empty());

            let temp_timer = client::create_timer(
                &server_url,
                TEST_TOKEN,
                &session.id,
                &CreateTimerRequest {
                    name: "cleanup-check".to_owned(),
                    cron_expr: "0 * * * *".to_owned(),
                    delay_seconds: 0,
                    prompt: "Hourly check".to_owned(),
                },
            )
            .await
            .expect("create cron timer");
            client::delete_timer(&server_url, TEST_TOKEN, &temp_timer.id)
                .await
                .expect("delete_timer");

            store.disconnect_events();

            let perf_agent = client::create_agent(
                &server_url,
                TEST_TOKEN,
                &AgentWriteRequest {
                    name: "PerfBot".to_owned(),
                    instructions: "Benchmark assistant.".to_owned(),
                    default_model_id: String::new(),
                    sandbox_driver: "none".to_owned(),
                    coding_driver: "disabled".to_owned(),
                },
            )
            .await
            .expect("create perf agent");
            let perf_session =
                client::open_conversation(&server_url, TEST_TOKEN, &perf_agent.id)
                    .await
                    .expect("open perf session");

            for turn in 0..100 {
                let key = format!("seed-idem-{turn}");
                let body = format!(
                    "seed-msg-{turn}: benchmark message payload with realistic conversational length for turn {turn}."
                );
                client::post_message(&server_url, TEST_TOKEN, &perf_session.id, &body, &key)
                    .await
                    .expect("seed post_message");
            }

            let seed_deadline = Instant::now() + Duration::from_secs(30);
            loop {
                let snap = client::get_snapshot(&server_url, TEST_TOKEN, &perf_session.id)
                    .await
                    .expect("check seeded 200 messages");
                let complete_count = snap
                    .messages
                    .iter()
                    .filter(|m| m.status == "complete")
                    .count();
                if complete_count >= 200 {
                    break;
                }
                assert!(
                    Instant::now() < seed_deadline,
                    "timed out waiting for 200 seeded messages, got {complete_count}"
                );
                tokio::time::sleep(Duration::from_millis(50)).await;
            }

            let warm = client::get_snapshot(&server_url, TEST_TOKEN, &perf_session.id)
                .await
                .expect("warmup snapshot");
            assert_eq!(warm.messages.len(), 200);

            let mut samples_ms = Vec::with_capacity(5);
            let mut fetch_parse_samples_ms = Vec::with_capacity(5);
            let mut materialize_samples_ms = Vec::with_capacity(5);
            let mut snapshot_json_bytes = 0_usize;
            for trial in 0..5 {
                let bench_store =
                    Owner::detached().run(|| Store::new_unstarted(&server_url, TEST_TOKEN));
                bench_store
                    .selected_agent
                    .set(Some(perf_agent.id.clone()));
                bench_store
                    .selected_session
                    .set(Some(perf_session.id.clone()));

                let t0 = Instant::now();
                let snap = client::get_snapshot(&server_url, TEST_TOKEN, &perf_session.id)
                    .await
                    .expect("200-message get_snapshot");
                let fetch_parse_ms = t0.elapsed().as_secs_f64() * 1000.0;
                if trial == 0 {
                    snapshot_json_bytes = serde_json::to_vec(&snap).map(|v| v.len()).unwrap_or(0);
                }
                let t1 = Instant::now();
                bench_store.install_snapshot(snap);
                let rendered_entries = bench_store.thread_count();
                let materialize_ms = t1.elapsed().as_secs_f64() * 1000.0;
                let elapsed_ms = t0.elapsed().as_secs_f64() * 1000.0;

                assert_eq!(
                    bench_store.messages.get().len(),
                    200,
                    "trial {trial} must materialize all 200 messages"
                );
                assert_eq!(rendered_entries, 200);
                assert!(
                    !bench_store
                        .messages
                        .get()
                        .last()
                        .unwrap()
                        .display_text()
                        .is_empty()
                );
                samples_ms.push(elapsed_ms);
                fetch_parse_samples_ms.push(fetch_parse_ms);
                materialize_samples_ms.push(materialize_ms);
            }

            assert_eq!(count_files_in_dir(&client_local_dir), 0);

            samples_ms.sort_by(|a, b| a.partial_cmp(b).unwrap());
            fetch_parse_samples_ms.sort_by(|a, b| a.partial_cmp(b).unwrap());
            materialize_samples_ms.sort_by(|a, b| a.partial_cmp(b).unwrap());
            let median_ms = samples_ms[2];
            let min_ms = samples_ms[0];
            let max_ms = samples_ms[4];
            let median_fetch_ms = fetch_parse_samples_ms[2];
            let median_mat_ms = materialize_samples_ms[2];
            println!(
                "BENCH_200_MSG_SNAPSHOT trials=5 errors=0 bytes={snapshot_json_bytes} median_ms={median_ms:.2} min_ms={min_ms:.2} max_ms={max_ms:.2} fetch_parse_median_ms={median_fetch_ms:.2} materialize_median_ms={median_mat_ms:.2} samples={samples_ms:.2?}"
            );
            assert!(
                median_ms < 120.0,
                "200-message snapshot sync median {median_ms:.2}ms exceeded 120ms bar"
            );
        })
        .await;
}
