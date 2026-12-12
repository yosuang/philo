use std::collections::hash_map::RandomState;
use std::collections::{HashMap, HashSet};
use std::hash::{BuildHasher, Hash, Hasher};
use std::sync::Arc;
use std::sync::atomic::{AtomicU64, Ordering};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use nsh_core::platform::Appearance;
use nsh_core::prelude::*;
use nsh_core::storage::Storage;
use tokio::sync::mpsc::{UnboundedSender, unbounded_channel};
use tokio::sync::{Mutex, Notify};

use crate::client::{self, WsCmd, WsEvent};
use crate::model::{
    Agent, AgentWriteRequest, Approval, CreateModelEndpointRequest, CreateTimerRequest,
    DEFAULT_SERVER, DIALECT_OPENAI_RESPONSES, DiscoveredModel, EventsReplay, HandTask,
    HandsCatalog, Health, MemoryFile, Message, ModelEndpoint, ROLE_BRAIN_PRIMARY, RoleBinding,
    ScoredMemoryChunk, Session, SessionSnapshot, ThreadEntry, Timer, ToolActivitySummary, WsFrame,
    build_thread_entries, covered_by_high_water, event_inside_snapshot, normalize_base,
    replace_transcript, server_connection_badge, server_host_label, session_activities,
    slugify_identifier, sort_messages, transcript_summary,
};

const SERVER_KEY: &str = "serverUrl";
const APPEARANCE_KEY: &str = "appearance";

const SUBSCRIBE_ACK_BUDGET: Duration = Duration::from_secs(5);
const SUBSCRIBE_ACK_SLICE: Duration = Duration::from_millis(10);
const READ_RETRY_BASE: Duration = Duration::from_secs(1);
const READ_RETRY_CAP: Duration = Duration::from_secs(20);

const LABEL_CONNECTING: &str = "Events: connecting";
const LABEL_CATCHING_UP: &str = "Events: catching up";
const LABEL_FAILED: &str = "Events: subscribe failed";
const LABEL_CONNECTED: &str = "Events: connected";
const LABEL_RECOVERED: &str = "Events: recovered";
const LABEL_DISCONNECTED: &str = "Events: disconnected";

fn subscribe_ack_polls() -> u32 {
    let polls = SUBSCRIBE_ACK_BUDGET.as_millis() / SUBSCRIBE_ACK_SLICE.as_millis();
    u32::try_from(polls).unwrap_or(500)
}

pub fn read_retry_delay(retry: u32) -> Duration {
    let shift = retry.min(16);
    READ_RETRY_BASE
        .saturating_mul(1_u32 << shift)
        .min(READ_RETRY_CAP)
}

fn report_synced(read_started_subscribed: bool, read_ok: bool) -> bool {
    read_started_subscribed && read_ok
}

fn extra_read_after_unready(subscribed_before: bool, subscribed_after: bool) -> bool {
    !subscribed_before && subscribed_after
}

fn new_submit_nonce() -> String {
    static NEXT_NONCE: AtomicU64 = AtomicU64::new(1);
    let seq = NEXT_NONCE.fetch_add(1, Ordering::Relaxed);
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0);
    let pid = std::process::id();
    let mut hasher = RandomState::new().build_hasher();
    nanos.hash(&mut hasher);
    pid.hash(&mut hasher);
    seq.hash(&mut hasher);
    let entropy = hasher.finish();
    format!("{nanos:x}-{pid:x}-{seq:x}-{entropy:016x}")
}

struct LiveGate {
    buffering: bool,
    conn_generation: u64,
    ws_generation: u64,
    pending: Vec<WsFrame>,
}

pub struct ReplayStep {
    pub saw_expired: bool,
    pub next: Option<i64>,
    pub applied_count: usize,
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Route {
    Chat,
    AgentForm,
    Settings,
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum SettingsTab {
    General,
    Server,
    Models,
}

impl SettingsTab {
    pub fn label(self) -> &'static str {
        match self {
            Self::General => "General",
            Self::Server => "Server",
            Self::Models => "Models",
        }
    }

    pub fn icon(self) -> &'static str {
        match self {
            Self::General => "sliders",
            Self::Server => "server",
            Self::Models => "cpu",
        }
    }
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum AppearanceChoice {
    System,
    Light,
    Dark,
}

impl AppearanceChoice {
    pub fn label(self) -> &'static str {
        match self {
            Self::System => "System",
            Self::Light => "Light",
            Self::Dark => "Dark",
        }
    }

    pub fn scheme(self) -> Appearance {
        match self {
            Self::System => Appearance::System,
            Self::Light => Appearance::Light,
            Self::Dark => Appearance::Dark,
        }
    }

    fn as_str(self) -> &'static str {
        match self {
            Self::System => "system",
            Self::Light => "light",
            Self::Dark => "dark",
        }
    }

    fn parse(value: &str) -> Self {
        match value {
            "light" => Self::Light,
            "dark" => Self::Dark,
            _ => Self::System,
        }
    }
}

pub struct StarterPrompt {
    pub icon: &'static str,
    pub color: &'static str,
    pub title: &'static str,
    pub detail: &'static str,
    pub prompt: &'static str,
}

static STARTER_CARDS: [StarterPrompt; 4] = [
    StarterPrompt {
        icon: "sparkle",
        color: "#d97736",
        title: "Plan today's priorities",
        detail: "Turn open work into an ordered checklist with clear next actions.",
        prompt: "Help me organize today's top priorities into an actionable plan.",
    },
    StarterPrompt {
        icon: "check",
        color: "#2b8a6e",
        title: "Save standing notes",
        detail: "Record project context or preferences in agent memory files.",
        prompt: "Save a semantic memory note summarizing our current engineering goals.",
    },
    StarterPrompt {
        icon: "clock",
        color: "#3b7bbf",
        title: "Schedule a reminder",
        detail: "Create a server-side timer that wakes the session even while offline.",
        prompt: "Schedule a timer in 15 minutes to check on deployment readiness.",
    },
    StarterPrompt {
        icon: "terminal",
        color: "#636ae0",
        title: "Review workspace state",
        detail: "Run sandbox checks with inline non-blocking approval cards.",
        prompt: "Inspect the workspace and summarize any blockers before we proceed.",
    },
];

static STARTER_CHIPS: [&str; 4] = [
    "What do you have in memory so far?",
    "Draft a concise weekly status update",
    "Set a 5-minute check-in timer",
    "Outline tradeoffs between two designs",
];

pub fn starter_cards() -> &'static [StarterPrompt; 4] {
    &STARTER_CARDS
}

pub fn starter_chips() -> &'static [&'static str; 4] {
    &STARTER_CHIPS
}

fn go(future: impl std::future::Future<Output = ()> + 'static) {
    if try_os().is_some() {
        std::mem::forget(spawn(future));
    } else {
        tokio::task::spawn_local(future);
    }
}

#[derive(Clone, Copy)]
pub struct Store {
    pub server_url: Signal<String>,
    pub auth_token: Signal<String>,
    pub server_draft: Signal<String>,
    pub token_draft: Signal<String>,
    pub health: Signal<Option<Health>>,
    pub server_error: Signal<Option<String>>,
    pub action_error: Signal<Option<String>>,
    pub status_notice: Signal<Option<String>>,
    pub hands: Signal<HandsCatalog>,
    pub endpoints: Signal<Vec<ModelEndpoint>>,
    pub discovered_models: Signal<HashMap<String, Vec<DiscoveredModel>>>,
    pub role_bindings: Signal<Vec<RoleBinding>>,
    pub agents: Signal<Vec<Agent>>,
    pub previews: Signal<HashMap<String, String>>,
    pub selected_agent: Signal<Option<String>>,
    pub selected_session: Signal<Option<String>>,
    pub current_session: Signal<Option<Session>>,
    pub messages: Signal<Vec<Message>>,
    pub approvals: Signal<Vec<Approval>>,
    thread_entries: Memo<Vec<ThreadEntry>>,
    pub hand_tasks: Signal<Vec<HandTask>>,
    pub timers: Signal<Vec<Timer>>,
    pub memories: Signal<Vec<MemoryFile>>,
    pub memory_hits: Signal<Vec<ScoredMemoryChunk>>,
    pub route: Signal<Route>,
    pub settings_tab: Signal<SettingsTab>,
    pub endpoint_editor_open: Signal<bool>,
    pub endpoint_editing_id: Signal<Option<String>>,
    pub discovering_endpoint: Signal<Option<String>>,
    pub saving_endpoint: Signal<bool>,
    pub sidebar_collapsed: Signal<bool>,
    pub search_open: Signal<bool>,
    pub search_query: Signal<String>,
    search_focus: Stored<bool>,
    pub details_open: Signal<bool>,
    pub memory_tab: Signal<bool>,
    pub expanded_items: Signal<HashSet<String>>,
    pub away_from_bottom: Signal<bool>,
    pub appearance: Signal<AppearanceChoice>,
    pub draft: Signal<String>,
    pub sending: Signal<bool>,
    pub socket_label: Signal<String>,
    pub rebuilt_from_snapshot: Signal<bool>,
    pub editing_agent: Signal<Option<String>>,
    pub form_name: Signal<String>,
    pub form_instructions: Signal<String>,
    pub form_model: Signal<String>,
    pub form_sandbox_driver: Signal<String>,
    pub form_coding_driver: Signal<String>,
    pub ep_id: Signal<String>,
    pub ep_label: Signal<String>,
    pub ep_dialect: Signal<String>,
    pub ep_base_url: Signal<String>,
    pub ep_api_key: Signal<String>,
    pub ep_session_header: Signal<String>,
    pub ep_allow_http: Signal<bool>,
    pub binding_endpoint_id: Signal<String>,
    pub binding_model_id: Signal<String>,
    pub timer_name: Signal<String>,
    pub timer_schedule: Signal<String>,
    pub timer_prompt: Signal<String>,
    pub memory_query: Signal<String>,
    pub memory_path: Signal<String>,
    pub memory_layer: Signal<String>,
    pub memory_content: Signal<String>,
    pub connection_generation: Signal<u64>,
    pub ws_generation: Signal<u64>,
    pub open_generation: Signal<u64>,
    pub business_high_water: Signal<i64>,
    socket_held: Signal<bool>,
    live_subscribed: Signal<String>,
    read_unsubscribed: Signal<bool>,
    subscribe_failed: Signal<bool>,
    retry_ticket: Signal<u64>,
    read_attempt: Signal<u32>,
    resume_lock: Stored<Arc<Mutex<()>>>,
    catchup_lock: Stored<Arc<Mutex<()>>>,
    socket_wake: Stored<Arc<Notify>>,
    ws_out: Stored<Option<UnboundedSender<WsCmd>>>,
    live_gate: Stored<Arc<std::sync::Mutex<LiveGate>>>,
    submit_serial: Signal<u64>,
    pending_submit: Stored<Option<(String, String, String)>>,
    pub transcript: Option<ElementRef>,
    pub search_field: Option<ElementRef>,
    pub name_field: Option<ElementRef>,
    pub composer: Option<ElementRef>,
}

impl Store {
    pub fn new_unstarted(initial_url: &str, initial_token: &str) -> Self {
        let normalized = normalize_base(initial_url).unwrap_or_else(|_| DEFAULT_SERVER.to_owned());
        let clean_token = initial_token.trim().to_owned();
        let (transcript, search_field, name_field, composer) = if try_os().is_some() {
            (
                Some(element_ref()),
                Some(element_ref()),
                Some(element_ref()),
                Some(element_ref()),
            )
        } else {
            (None, None, None, None)
        };
        let messages = signal(Vec::new());
        let approvals = signal(Vec::new());
        let thread_entries = computed(move || {
            let entries = messages.with(|msgs| {
                approvals.with(|apps| build_thread_entries(msgs, apps))
            });
            entries.into_iter().rev().collect()
        });
        Self {
            server_url: signal(normalized.clone()),
            auth_token: signal(clean_token.clone()),
            server_draft: signal(normalized),
            token_draft: signal(clean_token),
            health: signal(None),
            server_error: signal(None),
            action_error: signal(None),
            status_notice: signal(None),
            hands: signal(HandsCatalog {
                sandbox_drivers: vec!["none".to_owned()],
                coding_drivers: vec!["disabled".to_owned()],
            }),
            endpoints: signal(Vec::new()),
            discovered_models: signal(HashMap::new()),
            role_bindings: signal(Vec::new()),
            agents: signal(Vec::new()),
            previews: signal(HashMap::new()),
            selected_agent: signal(None),
            selected_session: signal(None),
            current_session: signal(None),
            messages,
            approvals,
            thread_entries,
            hand_tasks: signal(Vec::new()),
            timers: signal(Vec::new()),
            memories: signal(Vec::new()),
            memory_hits: signal(Vec::new()),
            route: signal(Route::Chat),
            settings_tab: signal(SettingsTab::General),
            endpoint_editor_open: signal(false),
            endpoint_editing_id: signal(None),
            discovering_endpoint: signal(None),
            saving_endpoint: signal(false),
            sidebar_collapsed: signal(false),
            search_open: signal(false),
            search_query: signal(String::new()),
            search_focus: stored(false),
            details_open: signal(false),
            memory_tab: signal(false),
            expanded_items: signal(HashSet::new()),
            away_from_bottom: signal(false),
            appearance: signal(AppearanceChoice::System),
            draft: signal(String::new()),
            sending: signal(false),
            socket_label: signal(LABEL_CONNECTING.to_owned()),
            rebuilt_from_snapshot: signal(false),
            editing_agent: signal(None),
            form_name: signal(String::new()),
            form_instructions: signal(String::new()),
            form_model: signal(String::new()),
            form_sandbox_driver: signal("none".to_owned()),
            form_coding_driver: signal("disabled".to_owned()),
            ep_id: signal(String::new()),
            ep_label: signal(String::new()),
            ep_dialect: signal(DIALECT_OPENAI_RESPONSES.to_owned()),
            ep_base_url: signal(String::new()),
            ep_api_key: signal(String::new()),
            ep_session_header: signal(String::new()),
            ep_allow_http: signal(false),
            binding_endpoint_id: signal(String::new()),
            binding_model_id: signal(String::new()),
            timer_name: signal(String::new()),
            timer_schedule: signal("60".to_owned()),
            timer_prompt: signal(String::new()),
            memory_query: signal(String::new()),
            memory_path: signal("/memories/notes.md".to_owned()),
            memory_layer: signal("semantic".to_owned()),
            memory_content: signal(String::new()),
            connection_generation: signal(1),
            ws_generation: signal(1),
            open_generation: signal(1),
            business_high_water: signal(0),
            socket_held: signal(false),
            live_subscribed: signal(String::new()),
            read_unsubscribed: signal(false),
            subscribe_failed: signal(false),
            retry_ticket: signal(0),
            read_attempt: signal(0),
            resume_lock: stored(Arc::new(Mutex::new(()))),
            catchup_lock: stored(Arc::new(Mutex::new(()))),
            socket_wake: stored(Arc::new(Notify::new())),
            ws_out: stored(None),
            live_gate: stored(Arc::new(std::sync::Mutex::new(LiveGate {
                buffering: false,
                conn_generation: 1,
                ws_generation: 1,
                pending: Vec::new(),
            }))),
            submit_serial: signal(0),
            pending_submit: stored(None),
            transcript,
            search_field,
            name_field,
            composer,
        }
    }

    pub fn boot() -> Self {
        let env_url = std::env::var("PHILO_SERVER_URL")
            .ok()
            .and_then(|raw| normalize_base(&raw).ok());
        let saved_url = Storage::get_item(SERVER_KEY).and_then(|raw| normalize_base(&raw).ok());
        let url = env_url
            .or(saved_url)
            .unwrap_or_else(|| DEFAULT_SERVER.to_owned());
        let token = std::env::var("PHILO_ACTOR_TOKEN")
            .ok()
            .map(|raw| raw.trim().to_owned())
            .unwrap_or_default();

        let store = Self::new_unstarted(&url, &token);
        let choice = Storage::get_item(APPEARANCE_KEY)
            .map(|raw| AppearanceChoice::parse(&raw))
            .unwrap_or(AppearanceChoice::System);
        store.set_appearance(choice);
        store.start_background_tasks();
        store.focus_composer();
        store
    }

    pub fn start_background_tasks(self) {
        self.refresh_all();
        self.supervise();
        if try_os().is_some() {
            let watch = self;
            std::mem::forget(set_interval(Duration::from_secs(15), move || {
                watch.refresh_status();
            }));
        }
    }

    pub fn is_connected(self) -> bool {
        !self.socket_held.get()
            && self.health.get().as_ref().is_some_and(Health::is_ok)
            && self.server_error.get().is_none()
    }

    pub fn connection_badge(self) -> &'static str {
        server_connection_badge(&self.server_url.get(), self.is_connected())
    }

    pub fn host_label(self) -> String {
        server_host_label(&self.server_url.get())
    }

    pub fn banner_text(self) -> Option<String> {
        self.action_error
            .get()
            .or_else(|| self.server_error.get())
            .or_else(|| self.status_notice.get())
    }

    pub fn dismiss_banner(self) {
        self.action_error.set(None);
        self.server_error.set(None);
        self.status_notice.set(None);
    }

    pub fn set_appearance(self, choice: AppearanceChoice) {
        self.appearance.set(choice);
        if try_os().is_some() {
            set_color_scheme(choice.scheme());
        }
        let _ = Storage::set_item(APPEARANCE_KEY, choice.as_str());
    }

    pub fn toggle_sidebar(self) {
        self.sidebar_collapsed.update(|collapsed| *collapsed = !*collapsed);
    }

    pub fn toggle_details(self) {
        self.details_open.update(|open| *open = !*open);
    }

    pub fn close_details(self) {
        self.details_open.set(false);
    }

    pub fn show_memory_tab(self, memory: bool) {
        self.memory_tab.set(memory);
        self.details_open.set(true);
    }

    pub fn toggle_expanded(self, key: String) {
        self.expanded_items.update(|set| {
            if !set.remove(&key) {
                set.insert(key);
            }
        });
    }

    pub fn is_expanded(self, key: &str) -> bool {
        self.expanded_items.with(|set| set.contains(key))
    }

    pub fn reveal_search(self) {
        self.search_focus.with(|flag| *flag = true);
        self.sidebar_collapsed.set(false);
        self.search_open.set(true);
    }

    pub fn take_search_focus(self) -> bool {
        self.search_focus.with(|flag| {
            if !*flag {
                return false;
            }
            *flag = false;
            true
        })
    }

    pub fn open_search(self) {
        if self.sidebar_collapsed.get() {
            self.reveal_search();
            return;
        }
        self.search_open.update(|open| *open = !*open);
        if self.search_open.get() {
            if try_os().is_some()
                && let Some(field) = self.search_field
            {
                set_timeout(Duration::from_millis(16), move || field.focus());
            }
        } else {
            self.search_query.set(String::new());
            self.focus_composer();
        }
    }

    pub fn dismiss_top(self) {
        if self.endpoint_editor_open.get() {
            self.close_endpoint_editor();
        } else if !self.search_query.get().trim().is_empty() || self.search_open.get() {
            self.search_open.set(false);
            self.search_query.set(String::new());
            self.focus_composer();
        } else if self.route.get() != Route::Chat {
            self.route.set(Route::Chat);
            self.focus_composer();
        } else if self.banner_text().is_some() {
            self.dismiss_banner();
        } else if self.details_open.get() {
            self.close_details();
        }
    }

    pub fn focus_composer(self) {
        if try_os().is_none() {
            return;
        }
        let Some(field) = self.composer else {
            return;
        };
        go(async move {
            for _ in 0..40 {
                timer(Duration::from_millis(24)).await;
                if self.route.get() != Route::Chat || self.search_open.get() {
                    return;
                }
                if field.node().is_some() {
                    field.focus();
                    return;
                }
            }
        });
    }

    pub fn show_newest(self, animated: bool) {
        if try_os().is_some()
            && let Some(transcript) = self.transcript
        {
            transcript.scroll_to_index(0, percentage(0.0), px(0.0), animated);
        }
    }

    pub fn jump_bottom(self) {
        self.away_from_bottom.set(false);
        self.show_newest(true);
    }

    pub fn note_scroll(self, offset_y: f32, content_h: f32, view_h: f32) {
        let max = (content_h - view_h).max(0.0);
        self.away_from_bottom.set(max - offset_y > 56.0);
    }

    pub fn open_settings(self) {
        if try_os().is_some() {
            dismiss_keyboard();
        }
        self.server_draft.set(self.server_url.get());
        self.token_draft.set(self.auth_token.get());
        self.action_error.set(None);
        self.route.set(Route::Settings);
        let store = self;
        go(async move {
            store.refresh_admin_async().await;
        });
    }

    pub fn open_settings_tab(self, tab: SettingsTab) {
        self.settings_tab.set(tab);
        self.open_settings();
    }

    pub fn open_new_endpoint(self) {
        self.endpoint_editing_id.set(None);
        self.ep_id.set(String::new());
        self.ep_label.set(String::new());
        self.ep_dialect.set(DIALECT_OPENAI_RESPONSES.to_owned());
        self.ep_base_url.set(String::new());
        self.ep_api_key.set(String::new());
        self.ep_session_header.set(String::new());
        self.ep_allow_http.set(false);
        self.action_error.set(None);
        self.endpoint_editor_open.set(true);
    }

    pub fn open_edit_endpoint(self, ep: &ModelEndpoint) {
        self.endpoint_editing_id.set(Some(ep.id.clone()));
        self.ep_id.set(ep.id.clone());
        self.ep_label.set(ep.label.clone());
        self.ep_dialect.set(if ep.dialect.is_empty() {
            DIALECT_OPENAI_RESPONSES.to_owned()
        } else {
            ep.dialect.clone()
        });
        self.ep_base_url.set(ep.base_url.clone());
        self.ep_api_key.set(String::new());
        self.ep_session_header.set(ep.session_header_name.clone());
        self.ep_allow_http.set(ep.allow_plain_http);
        self.action_error.set(None);
        self.endpoint_editor_open.set(true);
    }

    pub fn close_endpoint_editor(self) {
        self.endpoint_editor_open.set(false);
        self.endpoint_editing_id.set(None);
        self.action_error.set(None);
    }

    pub fn open_chat(self) {
        self.route.set(Route::Chat);
        self.focus_composer();
    }

    pub fn switch_connection(self, raw_url: &str, raw_token: &str) -> Result<u64, String> {
        let url = normalize_base(raw_url)?;
        let token = raw_token.trim().to_owned();
        let changed = self.server_url.get() != url || self.auth_token.get() != token;

        self.cancel_read_retry();
        self.discard_live_buffer();
        self.connection_generation.update(|g| *g += 1);
        self.ws_generation.update(|g| *g += 1);
        self.open_generation.update(|g| *g += 1);

        self.socket_held.set(false);
        self.wake_socket_supervisor();
        self.live_subscribed.set(String::new());
        self.read_unsubscribed.set(false);
        self.subscribe_failed.set(false);
        self.ws_out.replace(None);

        self.server_url.set(url.clone());
        self.server_draft.set(url.clone());
        self.auth_token.set(token.clone());
        self.token_draft.set(token);
        let _ = Storage::set_item(SERVER_KEY, &url);

        self.server_error.set(None);
        self.action_error.set(None);
        self.status_notice.set(None);
        self.socket_label.set(LABEL_CONNECTING.to_owned());

        if changed {
            self.health.set(None);
            self.agents.set(Vec::new());
            self.previews.set(HashMap::new());
            self.endpoints.set(Vec::new());
            self.discovered_models.set(HashMap::new());
            self.role_bindings.set(Vec::new());
            self.selected_agent.set(None);
            self.selected_session.set(None);
            self.current_session.set(None);
            self.messages.set(Vec::new());
            self.approvals.set(Vec::new());
            self.hand_tasks.set(Vec::new());
            self.timers.set(Vec::new());
            self.memories.set(Vec::new());
            self.memory_hits.set(Vec::new());
            self.business_high_water.set(0);
            self.rebuilt_from_snapshot.set(false);
            self.sending.set(false);
            self.saving_endpoint.set(false);
            self.discovering_endpoint.set(None);
            self.endpoint_editor_open.set(false);
            self.endpoint_editing_id.set(None);
        }

        Ok(self.connection_generation.get())
    }

    pub fn save_connection(self) {
        let url = self.server_draft.get();
        let token = self.token_draft.get();
        match self.switch_connection(&url, &token) {
            Ok(_) => {
                self.refresh_all();
            }
            Err(err) => self.action_error.set(Some(err)),
        }
    }

    pub fn disconnect_and_clear_token(self) {
        self.auth_token.set(String::new());
        self.token_draft.set(String::new());
        self.disconnect_events();
        self.health.set(None);
        self.agents.set(Vec::new());
        self.previews.set(HashMap::new());
        self.endpoints.set(Vec::new());
        self.discovered_models.set(HashMap::new());
        self.role_bindings.set(Vec::new());
        self.selected_agent.set(None);
        self.selected_session.set(None);
        self.current_session.set(None);
        self.messages.set(Vec::new());
        self.approvals.set(Vec::new());
        self.hand_tasks.set(Vec::new());
        self.timers.set(Vec::new());
        self.memories.set(Vec::new());
        self.memory_hits.set(Vec::new());
        self.business_high_water.set(0);
        self.rebuilt_from_snapshot.set(false);
        self.sending.set(false);
        self.saving_endpoint.set(false);
        self.discovering_endpoint.set(None);
        self.endpoint_editor_open.set(false);
        self.endpoint_editing_id.set(None);
        self.status_notice
            .set(Some("Disconnected and cleared bearer token from memory.".to_owned()));
    }

    pub fn disconnect_events(self) {
        self.cancel_read_retry();
        self.discard_live_buffer();
        self.socket_held.set(true);
        self.live_subscribed.set(String::new());
        self.ws_generation.update(|g| *g += 1);
        self.ws_out.replace(None);
        self.socket_label.set(LABEL_DISCONNECTED.to_owned());
    }

    pub fn reconnect_events(self) {
        self.socket_held.set(false);
        self.wake_socket_supervisor();
        self.live_subscribed.set(String::new());
        self.ws_generation.update(|g| *g += 1);
        self.ws_out.replace(None);
        self.socket_label.set(LABEL_CONNECTING.to_owned());
    }

    fn wake_socket_supervisor(self) {
        self.socket_wake.with(|notify| notify.notify_waiters());
    }

    pub fn refresh_all(self) {
        let store = self;
        go(async move {
            store.refresh_all_async().await;
        });
    }

    pub async fn refresh_all_async(self) {
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();

        let health_res = client::health(&url, &token).await;
        if !self.accept_health_reply(conn_gen, health_res) {
            return;
        }

        if let Ok(hands) = client::get_hands(&url, &token).await
            && self.same_connection(conn_gen)
        {
            self.install_hands(hands);
        }

        let agents_res = client::list_agents(&url, &token).await;
        if !self.accept_agents_reply(conn_gen, agents_res) {
            return;
        }

        self.refresh_admin_async().await;
        if !self.same_connection(conn_gen) {
            return;
        }

        let auto_select = self.selected_agent.get().or_else(|| {
            self.agents
                .with(|list| list.first().map(|agent| agent.id.clone()))
        });
        if let Some(session_id) = self.selected_session.get() {
            self.load_transcript(session_id).await;
        } else if let Some(agent_id) = auto_select {
            self.selected_agent.set(Some(agent_id.clone()));
            let open_gen = self.open_generation.get();
            self.resume_bot(conn_gen, agent_id, open_gen).await;
        }

        self.load_previews(conn_gen).await;
    }

    pub async fn refresh_admin_async(self) {
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();

        if let Ok(endpoints) = client::list_model_endpoints(&url, &token).await
            && self.same_connection(conn_gen)
        {
            if self.binding_endpoint_id.get().trim().is_empty()
                && let Some(first) = endpoints.first()
            {
                self.binding_endpoint_id.set(first.id.clone());
            }
            self.endpoints.set(endpoints);
        }
        if let Ok(bindings) = client::get_role_bindings(&url, &token).await
            && self.same_connection(conn_gen)
        {
            if let Some(primary) = bindings.iter().find(|b| b.role == ROLE_BRAIN_PRIMARY) {
                self.binding_endpoint_id.set(primary.endpoint_id.clone());
                self.binding_model_id.set(primary.model_id.clone());
            }
            self.role_bindings.set(bindings);
        }
    }

    pub fn refresh_status(self) {
        if self.socket_held.get() {
            return;
        }
        let store = self;
        go(async move {
            let conn_gen = store.connection_generation.get();
            let url = store.server_url.get();
            let token = store.auth_token.get();
            let res = client::health(&url, &token).await;
            let _ = store.accept_health_reply(conn_gen, res);
        });
    }

    pub fn accept_health_reply(self, conn_gen: u64, result: Result<Health, String>) -> bool {
        if !self.same_connection(conn_gen) {
            return false;
        }
        match result {
            Ok(health) => {
                let ok = health.is_ok();
                self.health.set(Some(health));
                if ok {
                    self.server_error.set(None);
                } else {
                    self.server_error
                        .set(Some("Server health reported unavailable.".to_owned()));
                }
                ok
            }
            Err(err) => {
                self.health.set(None);
                self.server_error.set(Some(err));
                false
            }
        }
    }

    pub fn accept_agents_reply(self, conn_gen: u64, result: Result<Vec<Agent>, String>) -> bool {
        if !self.same_connection(conn_gen) {
            return false;
        }
        match result {
            Ok(agents) => {
                if let Some(cur) = self.selected_agent.get()
                    && !agents.iter().any(|agent| agent.id == cur)
                {
                    self.selected_agent.set(None);
                    self.selected_session.set(None);
                    self.current_session.set(None);
                    self.messages.set(Vec::new());
                    self.approvals.set(Vec::new());
                    self.hand_tasks.set(Vec::new());
                    self.timers.set(Vec::new());
                    self.memories.set(Vec::new());
                }
                self.agents.set(agents);
                self.server_error.set(None);
                true
            }
            Err(err) => {
                self.server_error.set(Some(err));
                false
            }
        }
    }

    fn install_hands(self, catalog: HandsCatalog) {
        let sandbox = if catalog.sandbox_drivers.is_empty() {
            vec!["none".to_owned()]
        } else {
            catalog.sandbox_drivers
        };
        let coding = if catalog.coding_drivers.is_empty() {
            vec!["disabled".to_owned()]
        } else {
            catalog.coding_drivers
        };
        if !sandbox.contains(&self.form_sandbox_driver.get())
            && let Some(first) = sandbox.first()
        {
            self.form_sandbox_driver.set(first.clone());
        }
        if !coding.contains(&self.form_coding_driver.get())
            && let Some(first) = coding.first()
        {
            self.form_coding_driver.set(first.clone());
        }
        self.hands.set(HandsCatalog {
            sandbox_drivers: sandbox,
            coding_drivers: coding,
        });
    }

    pub fn visible_agents(self) -> Vec<Agent> {
        let query = self.search_query.get();
        self.agents.with(|list| {
            list.iter()
                .filter(|agent| agent.matches_query(&query, &self.preview(&agent.id)))
                .cloned()
                .collect()
        })
    }

    pub fn active_agent(self) -> Option<Agent> {
        let id = self.selected_agent.get()?;
        self.agents
            .with(|list| list.iter().find(|agent| agent.id == id).cloned())
    }

    pub fn active_agent_name(self) -> String {
        self.active_agent()
            .map(|agent| agent.name)
            .unwrap_or_else(|| "Philo".to_owned())
    }

    pub fn active_agent_shape(self) -> u8 {
        self.active_agent().map(|agent| agent.shape()).unwrap_or(0)
    }

    pub fn primary_binding(self) -> Option<RoleBinding> {
        self.role_bindings
            .with(|list| list.iter().find(|b| b.role == ROLE_BRAIN_PRIMARY).cloned())
    }

    pub fn preview(self, agent_id: &str) -> String {
        self.previews.with(|map| {
            map.get(agent_id)
                .cloned()
                .unwrap_or_else(|| "No messages yet".to_owned())
        })
    }

    pub fn streaming(self) -> bool {
        self.messages
            .with(|list| list.iter().any(Message::is_streaming))
    }

    pub fn inverted_thread_entries(self) -> Vec<ThreadEntry> {
        self.thread_entries.get()
    }

    pub fn thread_count(self) -> usize {
        self.thread_entries.with(Vec::len)
    }

    pub fn thread_keys(self) -> Vec<String> {
        self.thread_entries
            .with(|entries| entries.iter().map(ThreadEntry::key).collect())
    }

    pub fn thread_entry_at(self, index: usize) -> Option<ThreadEntry> {
        self.thread_entries.with(|entries| entries.get(index).cloned())
    }

    pub fn shows_suggestions(self) -> bool {
        self.route.get() == Route::Chat
            && self.selected_agent.get().is_some()
            && self.thread_count() == 0
    }

    pub fn fill_composer(self, prompt: &str) {
        self.draft.set(prompt.to_owned());
        self.focus_composer();
    }

    pub fn activities(self) -> Vec<ToolActivitySummary> {
        self.messages.with(|msgs| session_activities(msgs))
    }

    pub fn select_agent(self, id: String) {
        let same = self.selected_agent.get().as_deref() == Some(id.as_str());
        self.route.set(Route::Chat);
        self.action_error.set(None);
        if same && self.selected_session.get().is_some() {
            self.focus_composer();
            return;
        }
        if !same {
            self.cancel_read_retry();
            self.discard_live_buffer();
            self.subscribe_failed.set(false);
            self.open_generation.update(|g| *g += 1);
            self.selected_agent.set(Some(id.clone()));
            self.selected_session.set(None);
            self.current_session.set(None);
            self.messages.set(Vec::new());
            self.approvals.set(Vec::new());
            self.hand_tasks.set(Vec::new());
            self.timers.set(Vec::new());
            self.memories.set(Vec::new());
            self.memory_hits.set(Vec::new());
            self.rebuilt_from_snapshot.set(false);
            self.business_high_water.set(0);
            self.away_from_bottom.set(false);
        }
        let conn_gen = self.connection_generation.get();
        let open_gen = self.open_generation.get();
        let store = self;
        go(async move {
            store.resume_bot(conn_gen, id, open_gen).await;
        });
        self.focus_composer();
    }

    pub async fn open_agent_async(self, id: String) {
        self.cancel_read_retry();
        self.discard_live_buffer();
        self.open_generation.update(|g| *g += 1);
        self.selected_agent.set(Some(id.clone()));
        self.selected_session.set(None);
        self.current_session.set(None);
        self.messages.set(Vec::new());
        self.approvals.set(Vec::new());
        self.hand_tasks.set(Vec::new());
        self.timers.set(Vec::new());
        self.memories.set(Vec::new());
        self.business_high_water.set(0);
        let conn_gen = self.connection_generation.get();
        let open_gen = self.open_generation.get();
        self.resume_bot(conn_gen, id, open_gen).await;
    }

    pub fn open_new_agent(self) {
        let default_sandbox = self
            .hands
            .with(|h| h.sandbox_drivers.first().cloned())
            .unwrap_or_else(|| "none".to_owned());
        let default_coding = self
            .hands
            .with(|h| h.coding_drivers.first().cloned())
            .unwrap_or_else(|| "disabled".to_owned());
        self.editing_agent.set(None);
        self.form_name.set(String::new());
        self.form_instructions.set(String::new());
        self.form_model.set(String::new());
        self.form_sandbox_driver.set(default_sandbox);
        self.form_coding_driver.set(default_coding);
        self.action_error.set(None);
        self.route.set(Route::AgentForm);
        if try_os().is_some()
            && let Some(field) = self.name_field
        {
            set_timeout(Duration::from_millis(16), move || field.focus());
        }
    }

    pub fn open_edit_agent(self) {
        let Some(agent) = self.active_agent() else {
            self.action_error
                .set(Some("Select a bot first to edit its configuration.".to_owned()));
            return;
        };
        self.editing_agent.set(Some(agent.id));
        self.form_name.set(agent.name);
        self.form_instructions.set(agent.instructions);
        self.form_model.set(agent.default_model_id);
        self.form_sandbox_driver.set(if agent.sandbox_driver.is_empty() {
            "none".to_owned()
        } else {
            agent.sandbox_driver
        });
        self.form_coding_driver.set(if agent.coding_driver.is_empty() {
            "disabled".to_owned()
        } else {
            agent.coding_driver
        });
        self.action_error.set(None);
        self.route.set(Route::AgentForm);
        if try_os().is_some()
            && let Some(field) = self.name_field
        {
            set_timeout(Duration::from_millis(16), move || field.focus());
        }
    }

    pub fn save_agent(self) {
        let store = self;
        go(async move {
            store.save_agent_async().await;
        });
    }

    pub async fn save_agent_async(self) {
        let name = self.form_name.get().trim().to_owned();
        if name.is_empty() {
            self.action_error
                .set(Some("Bot name is required.".to_owned()));
            return;
        }
        let req = AgentWriteRequest {
            name,
            instructions: self.form_instructions.get(),
            default_model_id: self.form_model.get().trim().to_owned(),
            sandbox_driver: self.form_sandbox_driver.get().trim().to_owned(),
            coding_driver: self.form_coding_driver.get().trim().to_owned(),
        };
        let editing = self.editing_agent.get();
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        self.sending.set(true);
        self.action_error.set(None);

        let created = editing.is_none();
        let result = if let Some(id) = editing {
            client::patch_agent(&url, &token, &id, &req).await
        } else {
            client::create_agent(&url, &token, &req).await
        };
        if !self.same_connection(conn_gen) {
            return;
        }
        self.sending.set(false);
        match result {
            Ok(agent) => {
                let id = agent.id.clone();
                self.upsert_agent(agent);
                self.open_generation.update(|g| *g += 1);
                let open_gen = self.open_generation.get();
                self.selected_agent.set(Some(id.clone()));
                self.route.set(Route::Chat);
                if created {
                    self.selected_session.set(None);
                    self.current_session.set(None);
                    self.messages.set(Vec::new());
                    self.approvals.set(Vec::new());
                    self.hand_tasks.set(Vec::new());
                    self.timers.set(Vec::new());
                    self.memories.set(Vec::new());
                    self.business_high_water.set(0);
                }
                if let Ok(list) = client::list_agents(&url, &token).await
                    && self.same_connection(conn_gen)
                {
                    self.agents.set(list);
                }
                self.resume_bot(conn_gen, id, open_gen).await;
                self.focus_composer();
            }
            Err(err) => self.action_error.set(Some(err)),
        }
    }

    pub fn send(self) {
        let content = self.draft.get().trim().to_owned();
        if content.is_empty() || self.sending.get() {
            return;
        }
        self.draft.set(String::new());
        let store = self;
        go(async move {
            store.send_text_async(content).await;
        });
    }

    pub async fn send_text_async(self, content: String) {
        let trimmed = content.trim().to_owned();
        if trimmed.is_empty() {
            return;
        }
        let Some(agent_id) = self.selected_agent.get() else {
            self.draft.set(trimmed);
            self.action_error
                .set(Some("Create or select a bot before sending.".to_owned()));
            return;
        };
        let conn_gen = self.connection_generation.get();
        let open_gen = self.open_generation.get();
        self.sending.set(true);
        self.action_error.set(None);

        let session_id = if let Some(existing) = self.selected_session.get() {
            existing
        } else {
            self.resume_bot(conn_gen, agent_id.clone(), open_gen).await;
            if !self.same_connection(conn_gen)
                || self.selected_agent.get().as_deref() != Some(agent_id.as_str())
            {
                self.sending.set(false);
                return;
            }
            match self.selected_session.get() {
                Some(id) => id,
                None => {
                    self.sending.set(false);
                    self.draft.set(trimmed);
                    if self.action_error.get().is_none() {
                        self.action_error
                            .set(Some("Session is not ready yet.".to_owned()));
                    }
                    return;
                }
            }
        };

        let url = self.server_url.get();
        let token = self.auth_token.get();
        let key = self.submit_key(&session_id, &trimmed);
        let result = client::post_message(&url, &token, &session_id, &trimmed, &key).await;
        if !self.same_connection(conn_gen) {
            return;
        }
        self.sending.set(false);
        match result {
            Ok(posted) => {
                self.clear_submit(&session_id, &trimmed);
                if self.selected_session.get().as_deref() != Some(session_id.as_str()) {
                    return;
                }
                self.upsert_message(posted.message);
                if posted.cursor == self.business_high_water.get() + 1 {
                    self.business_high_water.set(posted.cursor);
                }
                self.away_from_bottom.set(false);
                self.show_newest(false);
                self.focus_composer();
            }
            Err(err) => {
                if err.contains("idempotency_conflict") {
                    self.clear_submit(&session_id, &trimmed);
                }
                if self.selected_agent.get().as_deref() == Some(agent_id.as_str()) {
                    self.draft.set(trimmed);
                    self.action_error.set(Some(err));
                }
            }
        }
    }

    pub fn cancel_reply(self) {
        let Some(session_id) = self.selected_session.get() else {
            return;
        };
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        self.action_error.set(None);
        let store = self;
        go(async move {
            match client::cancel_session(&url, &token, &session_id).await {
                Ok(_) => {
                    if store.same_connection(conn_gen) {
                        store.load_transcript(session_id).await;
                    }
                }
                Err(err) => {
                    if store.same_connection(conn_gen) {
                        store.action_error.set(Some(err));
                    }
                }
            }
        });
    }

    pub fn compact_current_session(self) {
        let Some(session_id) = self.selected_session.get() else {
            return;
        };
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        self.action_error.set(None);
        let store = self;
        go(async move {
            match client::compact_session(&url, &token, &session_id, Some(4)).await {
                Ok(compacted) => {
                    if store.same_connection(conn_gen) {
                        let msg = if compacted {
                            "Compacted older context turns into a checkpoint."
                        } else {
                            "Context fits within budget without a new checkpoint."
                        };
                        store.status_notice.set(Some(msg.to_owned()));
                        store.refresh_session_aux(conn_gen, &session_id).await;
                    }
                }
                Err(err) => {
                    if store.same_connection(conn_gen) {
                        store.action_error.set(Some(err));
                    }
                }
            }
        });
    }

    pub fn decide_approval(self, approval_id: String, decision: &'static str) {
        let store = self;
        go(async move {
            store.decide_approval_async(approval_id, decision).await;
        });
    }

    pub async fn decide_approval_async(self, approval_id: String, decision: &str) {
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        self.action_error.set(None);

        let decided = client::decide_approval(&url, &token, &approval_id, decision).await;
        if !self.same_connection(conn_gen) {
            return;
        }
        match decided {
            Ok(updated) => {
                self.upsert_approval(updated);
            }
            Err(err) => {
                self.action_error.set(Some(err));
            }
        }
        if let Some(session_id) = self.selected_session.get()
            && let Ok(cards) = client::list_approvals(&url, &token, &session_id).await
            && self.same_connection(conn_gen)
            && self.same_session(&session_id)
        {
            self.merge_approvals(cards);
        }
    }

    pub fn existing_endpoint_secret_id(self, endpoint_id: &str) -> String {
        self.endpoints.with(|list| {
            list.iter()
                .find(|ep| ep.id == endpoint_id)
                .map(|ep| ep.api_key_secret_id.clone())
                .unwrap_or_default()
        })
    }

    pub fn save_model_endpoint(self) {
        let store = self;
        go(async move {
            store.save_model_endpoint_async().await;
        });
    }

    pub async fn save_model_endpoint_async(self) {
        let label = self.ep_label.get().trim().to_owned();
        let base_url = self.ep_base_url.get().trim().to_owned();
        let dialect = self.ep_dialect.get().trim().to_owned();
        if label.is_empty() || base_url.is_empty() {
            self.action_error
                .set(Some("Endpoint label and base URL are required.".to_owned()));
            return;
        }
        let raw_id = self.ep_id.get();
        let ep_id = if raw_id.trim().is_empty() {
            slugify_identifier(&label, "endpoint")
        } else {
            slugify_identifier(&raw_id, "endpoint")
        };
        let api_key = self.ep_api_key.get().trim().to_owned();
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        self.action_error.set(None);
        self.saving_endpoint.set(true);

        let mut secret_id = self.existing_endpoint_secret_id(&ep_id);
        if !api_key.is_empty() {
            secret_id = format!("ep-{ep_id}-key");
            if let Err(err) = client::put_secret(&url, &token, &secret_id, &api_key).await {
                if self.same_connection(conn_gen) {
                    self.saving_endpoint.set(false);
                    self.action_error.set(Some(err));
                }
                return;
            }
        }
        if !self.same_connection(conn_gen) {
            return;
        }
        let req = CreateModelEndpointRequest {
            id: ep_id,
            label,
            dialect,
            base_url,
            api_key_secret_id: secret_id,
            session_header_name: self.ep_session_header.get().trim().to_owned(),
            allow_plain_http: self.ep_allow_http.get(),
        };
        match client::create_model_endpoint(&url, &token, &req).await {
            Ok(saved) => {
                if !self.same_connection(conn_gen) {
                    return;
                }
                self.saving_endpoint.set(false);
                self.endpoint_editor_open.set(false);
                self.endpoint_editing_id.set(None);
                self.ep_id.set(String::new());
                self.ep_label.set(String::new());
                self.ep_base_url.set(String::new());
                self.ep_api_key.set(String::new());
                self.ep_session_header.set(String::new());
                self.status_notice
                    .set(Some(format!("Saved model endpoint {}.", saved.label)));
                self.refresh_admin_async().await;
                if self.same_connection(conn_gen) && self.primary_binding().is_none() {
                    self.binding_endpoint_id.set(saved.id);
                }
            }
            Err(err) => {
                if self.same_connection(conn_gen) {
                    self.saving_endpoint.set(false);
                    self.action_error.set(Some(err));
                }
            }
        }
    }

    pub fn remove_model_endpoint(self, endpoint_id: String) {
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        self.action_error.set(None);
        let store = self;
        go(async move {
            match client::delete_model_endpoint(&url, &token, &endpoint_id).await {
                Ok(()) => {
                    if store.same_connection(conn_gen) {
                        store.discovered_models.update(|map| {
                            map.remove(&endpoint_id);
                        });
                        store.refresh_admin_async().await;
                    }
                }
                Err(err) => {
                    if store.same_connection(conn_gen) {
                        store.action_error.set(Some(err));
                    }
                }
            }
        });
    }

    pub fn discover_endpoint_models(self, endpoint_id: String) {
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        self.action_error.set(None);
        self.discovering_endpoint.set(Some(endpoint_id.clone()));
        let store = self;
        go(async move {
            let result = client::list_endpoint_models(&url, &token, &endpoint_id).await;
            if store.same_connection(conn_gen)
                && store.discovering_endpoint.get().as_deref() == Some(endpoint_id.as_str())
            {
                store.discovering_endpoint.set(None);
            }
            match result {
                Ok(models) => {
                    if store.same_connection(conn_gen) {
                        let count = models.len();
                        store.discovered_models.update(|map| {
                            map.insert(endpoint_id.clone(), models);
                        });
                        store.binding_endpoint_id.set(endpoint_id);
                        store
                            .status_notice
                            .set(Some(format!("Discovered {count} models.")));
                    }
                }
                Err(err) => {
                    if store.same_connection(conn_gen) {
                        store.action_error.set(Some(err));
                    }
                }
            }
        });
    }

    pub fn bind_primary_role(self, endpoint_id: String, model_id: String) {
        self.binding_endpoint_id.set(endpoint_id);
        self.binding_model_id.set(model_id);
        self.save_primary_binding();
    }

    pub fn save_primary_binding(self) {
        let endpoint_id = self.binding_endpoint_id.get().trim().to_owned();
        let model_id = self.binding_model_id.get().trim().to_owned();
        if endpoint_id.is_empty() || model_id.is_empty() {
            self.action_error.set(Some(
                "Endpoint ID and Model ID are required for brain.primary.".to_owned(),
            ));
            return;
        }
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        self.action_error.set(None);
        let store = self;
        go(async move {
            match client::put_role_binding(&url, &token, ROLE_BRAIN_PRIMARY, &endpoint_id, &model_id)
                .await
            {
                Ok(saved) => {
                    if store.same_connection(conn_gen) {
                        store.status_notice.set(Some(format!(
                            "Bound {} to {} / {}.",
                            saved.role, saved.endpoint_id, saved.model_id
                        )));
                        store.refresh_admin_async().await;
                    }
                }
                Err(err) => {
                    if store.same_connection(conn_gen) {
                        store.action_error.set(Some(err));
                    }
                }
            }
        });
    }

    pub fn add_timer(self) {
        let Some(session_id) = self.selected_session.get() else {
            self.action_error
                .set(Some("Open a bot conversation before adding a timer.".to_owned()));
            return;
        };
        let name = self.timer_name.get().trim().to_owned();
        let schedule = self.timer_schedule.get().trim().to_owned();
        let prompt = self.timer_prompt.get().trim().to_owned();
        if name.is_empty() || schedule.is_empty() || prompt.is_empty() {
            self.action_error
                .set(Some("Timer name, schedule, and prompt are required.".to_owned()));
            return;
        }
        let req = if let Ok(seconds) = schedule.parse::<i64>() {
            if seconds <= 0 {
                self.action_error
                    .set(Some("Timer delay in seconds must be positive.".to_owned()));
                return;
            }
            CreateTimerRequest {
                name,
                cron_expr: String::new(),
                delay_seconds: seconds,
                prompt,
            }
        } else {
            CreateTimerRequest {
                name,
                cron_expr: schedule,
                delay_seconds: 0,
                prompt,
            }
        };
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        self.action_error.set(None);
        let store = self;
        go(async move {
            match client::create_timer(&url, &token, &session_id, &req).await {
                Ok(created) => {
                    if store.same_connection(conn_gen) && store.same_session(&session_id) {
                        store.timer_name.set(String::new());
                        store.timer_prompt.set(String::new());
                        store.timers.update(|list| {
                            list.retain(|t| t.id != created.id);
                            list.push(created);
                        });
                    }
                }
                Err(err) => {
                    if store.same_connection(conn_gen) {
                        store.action_error.set(Some(err));
                    }
                }
            }
        });
    }

    pub fn remove_timer(self, timer_id: String) {
        let Some(session_id) = self.selected_session.get() else {
            return;
        };
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        self.action_error.set(None);
        let store = self;
        go(async move {
            match client::delete_timer(&url, &token, &timer_id).await {
                Ok(()) => {
                    if store.same_connection(conn_gen) && store.same_session(&session_id) {
                        store.timers.update(|list| list.retain(|t| t.id != timer_id));
                    }
                }
                Err(err) => {
                    if store.same_connection(conn_gen) {
                        store.action_error.set(Some(err));
                    }
                }
            }
        });
    }

    pub fn save_memory_file(self) {
        let Some(agent_id) = self.selected_agent.get() else {
            self.action_error
                .set(Some("Select a bot before saving a memory file.".to_owned()));
            return;
        };
        let path = self.memory_path.get().trim().to_owned();
        let layer = self.memory_layer.get().trim().to_owned();
        let content = self.memory_content.get();
        if path.is_empty() || content.trim().is_empty() {
            self.action_error
                .set(Some("Memory path and content are required.".to_owned()));
            return;
        }
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        self.action_error.set(None);
        let store = self;
        go(async move {
            match client::put_memory(&url, &token, &agent_id, &path, &layer, &content).await {
                Ok(saved) => {
                    if store.same_connection(conn_gen)
                        && store.selected_agent.get().as_deref() == Some(agent_id.as_str())
                    {
                        store.memory_content.set(String::new());
                        store.memories.update(|files| {
                            if let Some(slot) = files.iter_mut().find(|f| f.path == saved.path) {
                                *slot = saved;
                            } else {
                                files.push(saved);
                            }
                        });
                    }
                }
                Err(err) => {
                    if store.same_connection(conn_gen) {
                        store.action_error.set(Some(err));
                    }
                }
            }
        });
    }

    pub fn run_memory_search(self) {
        let Some(agent_id) = self.selected_agent.get() else {
            return;
        };
        let query = self.memory_query.get().trim().to_owned();
        if query.is_empty() {
            self.memory_hits.set(Vec::new());
            return;
        }
        let conn_gen = self.connection_generation.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        self.action_error.set(None);
        let store = self;
        go(async move {
            match client::search_memories(&url, &token, &agent_id, &query, 8).await {
                Ok(hits) => {
                    if store.same_connection(conn_gen)
                        && store.selected_agent.get().as_deref() == Some(agent_id.as_str())
                    {
                        store.memory_hits.set(hits);
                    }
                }
                Err(err) => {
                    if store.same_connection(conn_gen) {
                        store.action_error.set(Some(err));
                    }
                }
            }
        });
    }

    fn same_connection(self, conn_gen: u64) -> bool {
        self.connection_generation.get() == conn_gen
    }

    fn same_session(self, session_id: &str) -> bool {
        self.selected_session.get().as_deref() == Some(session_id)
    }

    fn still_opening(self, conn_gen: u64, agent_id: &str, open_gen: u64) -> bool {
        self.same_connection(conn_gen)
            && self.selected_agent.get().as_deref() == Some(agent_id)
            && self.open_generation.get() == open_gen
    }

    fn still_live(self, conn_gen: u64, ws_gen: u64) -> bool {
        self.same_connection(conn_gen)
            && self.ws_generation.get() == ws_gen
            && !self.socket_held.get()
    }

    async fn resume_bot(self, conn_gen: u64, agent_id: String, open_gen: u64) {
        let lock = self.resume_lock.with(|lock| Arc::clone(lock));
        let _guard = lock.lock().await;
        if !self.still_opening(conn_gen, &agent_id, open_gen) {
            return;
        }
        let url = self.server_url.get();
        let token = self.auth_token.get();
        let session = match client::open_conversation(&url, &token, &agent_id).await {
            Ok(session) => session,
            Err(err) => {
                if self.still_opening(conn_gen, &agent_id, open_gen) {
                    self.action_error.set(Some(err));
                }
                return;
            }
        };
        if !self.still_opening(conn_gen, &agent_id, open_gen) {
            return;
        }
        let session_id = session.id.clone();
        self.current_session.set(Some(session));
        self.selected_session.set(Some(session_id.clone()));
        self.begin_live_buffer();
        self.subscribe(&session_id);
        self.load_transcript(session_id).await;
        self.refresh_agent_memories(conn_gen, &agent_id).await;
    }

    async fn refresh_agent_memories(self, conn_gen: u64, agent_id: &str) {
        if !self.same_connection(conn_gen) {
            return;
        }
        let url = self.server_url.get();
        let token = self.auth_token.get();
        if let Ok(files) = client::list_memories(&url, &token, agent_id, None).await
            && self.same_connection(conn_gen)
            && self.selected_agent.get().as_deref() == Some(agent_id)
        {
            self.memories.set(files);
        }
    }

    async fn refresh_session_aux(self, conn_gen: u64, session_id: &str) {
        if !self.same_connection(conn_gen) || !self.same_session(session_id) {
            return;
        }
        let url = self.server_url.get();
        let token = self.auth_token.get();
        if let Ok(sess) = client::get_session(&url, &token, session_id).await
            && self.same_connection(conn_gen)
            && self.same_session(session_id)
        {
            self.current_session.set(Some(sess));
        }
        if let Ok(timers) = client::list_timers(&url, &token, session_id).await
            && self.same_connection(conn_gen)
            && self.same_session(session_id)
        {
            self.timers.set(timers);
        }
        if let Some(agent_id) = self.selected_agent.get() {
            self.refresh_agent_memories(conn_gen, &agent_id).await;
        }
    }

    async fn load_previews(self, conn_gen: u64) {
        let agents = self.agents.get();
        let url = self.server_url.get();
        let token = self.auth_token.get();
        for agent in agents {
            if !self.same_connection(conn_gen) {
                return;
            }
            if self.selected_agent.get().as_deref() == Some(agent.id.as_str())
                && self.messages.with(|list| !list.is_empty())
            {
                self.remember_preview();
                continue;
            }
            let Ok(session) = client::open_conversation(&url, &token, &agent.id).await else {
                continue;
            };
            if !self.same_connection(conn_gen) {
                return;
            }
            let Ok(snap) = client::get_snapshot(&url, &token, &session.id).await else {
                continue;
            };
            if !self.same_connection(conn_gen) {
                return;
            }
            let summary = transcript_summary(&snap.messages);
            self.previews.update(|map| {
                map.insert(agent.id.clone(), summary);
            });
        }
    }

    fn remember_preview(self) {
        let Some(agent_id) = self.selected_agent.get() else {
            return;
        };
        let summary = self.messages.with(|list| transcript_summary(list));
        self.previews.update(|map| {
            map.insert(agent_id, summary);
        });
    }

    pub async fn load_transcript(self, session_id: String) {
        let lock = self.catchup_lock.with(|lock| Arc::clone(lock));
        let _guard = lock.lock().await;
        let conn_gen = self.connection_generation.get();
        let ws_gen = self.ws_generation.get();
        if !self.same_session(&session_id) || !self.same_connection(conn_gen) {
            return;
        }

        if self.socket_held.get() {
            let url = self.server_url.get();
            let token = self.auth_token.get();
            if let Ok(snap) = client::get_snapshot(&url, &token, &session_id).await
                && self.same_connection(conn_gen)
                && self.same_session(&session_id)
            {
                self.install_snapshot(snap);
            }
            return;
        }

        self.begin_live_buffer();
        if self.live_subscribed.get() != session_id && self.ws_out.with(|slot| slot.is_some()) {
            self.subscribe(&session_id);
            for _ in 0..subscribe_ack_polls() {
                if self.live_subscribed.get() == session_id
                    || !self.same_session(&session_id)
                    || !self.still_live(conn_gen, ws_gen)
                {
                    break;
                }
                timer(SUBSCRIBE_ACK_SLICE).await;
            }
        }
        if !self.same_session(&session_id) || !self.still_live(conn_gen, ws_gen) {
            self.discard_live_buffer();
            return;
        }
        let started_subscribed = self.live_subscribed.get() == session_id;
        self.read_unsubscribed.set(!started_subscribed);
        let mut read_ok = self.catch_up(conn_gen, ws_gen, session_id.clone()).await;
        let ack_during = extra_read_after_unready(
            started_subscribed,
            self.same_session(&session_id)
                && self.still_live(conn_gen, ws_gen)
                && self.live_subscribed.get() == session_id,
        );
        if ack_during {
            self.read_unsubscribed.set(false);
            read_ok = self.catch_up(conn_gen, ws_gen, session_id.clone()).await;
        }
        if self.same_session(&session_id) && self.still_live(conn_gen, ws_gen) {
            self.finish_live_buffer();
        } else {
            self.discard_live_buffer();
            return;
        }
        if !self.same_session(&session_id) || !self.still_live(conn_gen, ws_gen) {
            return;
        }
        if report_synced(started_subscribed || ack_during, read_ok) {
            self.read_attempt.set(0);
            self.mark_synced(conn_gen, ws_gen);
        } else if !read_ok {
            self.mark_subscribe_failed(conn_gen, ws_gen);
            self.schedule_read_retry(session_id, conn_gen, ws_gen);
        } else {
            self.mark_subscribe_failed(conn_gen, ws_gen);
            if self.ws_out.with(|slot| slot.is_some()) {
                self.schedule_subscribe_retry(session_id, conn_gen, ws_gen);
            }
        }
    }

    async fn catch_up(self, conn_gen: u64, ws_gen: u64, session_id: String) -> bool {
        let url = self.server_url.get();
        let token = self.auth_token.get();
        if !self.same_session(&session_id) || !self.still_live(conn_gen, ws_gen) {
            return false;
        }

        if self.messages.with(Vec::is_empty) && self.business_high_water.get() == 0 {
            return match client::get_snapshot(&url, &token, &session_id).await {
                Ok(snap) => {
                    if self.same_session(&session_id) && self.still_live(conn_gen, ws_gen) {
                        self.install_snapshot(snap);
                        true
                    } else {
                        false
                    }
                }
                Err(_) => false,
            };
        }

        let mut after = self.business_high_water.get();
        let mut saw_expired = false;
        let mut read_ok = false;
        let mut total_applied = 0_usize;
        for _ in 0..8 {
            if !self.same_session(&session_id) || !self.still_live(conn_gen, ws_gen) {
                break;
            }
            match client::list_session_events(&url, &token, &session_id, after).await {
                Ok(replay) => {
                    if !self.same_session(&session_id) || !self.still_live(conn_gen, ws_gen) {
                        break;
                    }
                    read_ok = true;
                    let step = self.install_replay(replay, after, saw_expired);
                    saw_expired = step.saw_expired;
                    total_applied += step.applied_count;
                    match step.next {
                        Some(next) => after = next,
                        None => break,
                    }
                }
                Err(_) => {
                    read_ok = false;
                    break;
                }
            }
        }
        if total_applied > 0 && !saw_expired {
            self.refresh_session_aux(conn_gen, &session_id).await;
        }
        self.remember_preview();
        read_ok
    }

    pub fn install_replay(self, replay: EventsReplay, after: i64, saw_expired: bool) -> ReplayStep {
        match replay {
            EventsReplay::Expired(snap) => {
                let high = snap.high_water;
                let count = snap.messages.len();
                self.install_snapshot(snap);
                self.rebuilt_from_snapshot.set(true);
                let next = (high > after).then_some(high);
                ReplayStep {
                    saw_expired: true,
                    next,
                    applied_count: count,
                }
            }
            EventsReplay::Events { events, high_water } => {
                if events.is_empty() {
                    if high_water > self.business_high_water.get() {
                        self.business_high_water.set(high_water);
                    }
                    return ReplayStep {
                        saw_expired,
                        next: None,
                        applied_count: 0,
                    };
                }
                if !saw_expired {
                    self.rebuilt_from_snapshot.set(false);
                }
                let mut applied = 0_usize;
                for envelope in &events {
                    if let Ok(frame) = envelope.into_frame() {
                        self.apply_frame(frame, true);
                        applied += 1;
                    }
                    if envelope.cursor > self.business_high_water.get() {
                        self.business_high_water.set(envelope.cursor);
                    }
                }
                if high_water > self.business_high_water.get() {
                    self.business_high_water.set(high_water);
                }
                let next_cursor = self.business_high_water.get();
                let next = (events.len() >= 500 && next_cursor > after).then_some(next_cursor);
                ReplayStep {
                    saw_expired,
                    next,
                    applied_count: applied,
                }
            }
        }
    }

    pub fn install_snapshot(self, snap: SessionSnapshot) {
        let mut installed = Vec::new();
        replace_transcript(&mut installed, snap.messages);
        if !snap.session.id.is_empty() {
            self.current_session.set(Some(snap.session));
        }
        self.messages.set(installed);
        self.approvals.set(snap.approvals);
        self.hand_tasks.set(snap.hand_tasks);
        self.timers.set(snap.timers);
        self.business_high_water.set(snap.high_water);
        self.remember_preview();
    }

    fn mark_synced(self, conn_gen: u64, ws_gen: u64) {
        if !self.still_live(conn_gen, ws_gen) {
            return;
        }
        self.read_unsubscribed.set(false);
        self.retry_ticket.update(|ticket| *ticket += 1);
        if self.subscribe_failed.get() {
            self.socket_label.set(LABEL_RECOVERED.to_owned());
        } else {
            self.socket_label.set(LABEL_CONNECTED.to_owned());
        }
    }

    fn mark_subscribe_failed(self, conn_gen: u64, ws_gen: u64) {
        if !self.still_live(conn_gen, ws_gen) {
            return;
        }
        self.subscribe_failed.set(true);
        self.socket_label.set(LABEL_FAILED.to_owned());
    }

    fn cancel_read_retry(self) {
        self.retry_ticket.update(|ticket| *ticket += 1);
        self.read_attempt.set(0);
    }

    fn schedule_subscribe_retry(self, session_id: String, conn_gen: u64, ws_gen: u64) {
        self.spawn_read_retry(session_id, conn_gen, ws_gen, Duration::from_millis(200));
    }

    fn schedule_read_retry(self, session_id: String, conn_gen: u64, ws_gen: u64) {
        let attempt = self.read_attempt.get();
        self.read_attempt.update(|n| *n = n.saturating_add(1));
        let delay = read_retry_delay(attempt);
        self.spawn_read_retry(session_id, conn_gen, ws_gen, delay);
    }

    fn spawn_read_retry(
        self,
        session_id: String,
        conn_gen: u64,
        ws_gen: u64,
        delay: Duration,
    ) {
        self.retry_ticket.update(|ticket| *ticket += 1);
        let ticket = self.retry_ticket.get();
        let store = self;
        go(async move {
            if !delay.is_zero() {
                timer(delay).await;
            }
            if store.retry_ticket.get() != ticket || !store.still_live(conn_gen, ws_gen) {
                return;
            }
            if !store.same_session(&session_id) {
                return;
            }
            store.load_transcript(session_id).await;
        });
    }

    fn begin_live_buffer(self) {
        let conn_gen = self.connection_generation.get();
        let ws_gen = self.ws_generation.get();
        self.live_gate.with(|gate| {
            let mut gate = gate.lock().expect("live gate");
            if gate.conn_generation != conn_gen || gate.ws_generation != ws_gen {
                gate.pending.clear();
            }
            gate.conn_generation = conn_gen;
            gate.ws_generation = ws_gen;
            gate.buffering = true;
        });
    }

    fn discard_live_buffer(self) {
        self.live_gate.with(|gate| {
            let mut gate = gate.lock().expect("live gate");
            gate.pending.clear();
            gate.buffering = false;
        });
    }

    fn buffering_live(self) -> bool {
        self.live_gate
            .with(|gate| gate.lock().expect("live gate").buffering)
    }

    fn finish_live_buffer(self) {
        let conn_gen = self.connection_generation.get();
        let ws_gen = self.ws_generation.get();
        loop {
            let batch = self.live_gate.with(|gate| {
                let mut gate = gate.lock().expect("live gate");
                if gate.conn_generation != conn_gen || gate.ws_generation != ws_gen {
                    gate.pending.clear();
                    gate.buffering = false;
                    return Vec::new();
                }
                let batch = std::mem::take(&mut gate.pending);
                if batch.is_empty() {
                    gate.buffering = false;
                }
                batch
            });
            if batch.is_empty()
                || !self.same_connection(conn_gen)
                || self.ws_generation.get() != ws_gen
            {
                if !self.same_connection(conn_gen) || self.ws_generation.get() != ws_gen {
                    self.discard_live_buffer();
                }
                break;
            }
            let open = self.selected_session.get();
            for frame in batch {
                if let Some(session_id) = frame.session_id()
                    && open.as_deref() != Some(session_id)
                {
                    continue;
                }
                let high = self.business_high_water.get();
                if covered_by_high_water(&frame, high) {
                    continue;
                }
                self.apply_frame(frame, false);
            }
        }
    }

    pub fn accept_ws_frame(self, conn_gen: u64, ws_gen: u64, frame: WsFrame) -> bool {
        if !self.still_live(conn_gen, ws_gen) {
            return false;
        }
        if let WsFrame::Subscribed { ref session_id } = frame {
            if !session_id.is_empty() && self.same_session(session_id) {
                let became_ready = self.live_subscribed.get() != *session_id;
                self.live_subscribed.set(session_id.clone());
                if became_ready && self.read_unsubscribed.get() && !self.buffering_live() {
                    self.read_unsubscribed.set(false);
                    let store = self;
                    let sid = session_id.clone();
                    go(async move {
                        store.load_transcript(sid).await;
                    });
                }
            }
            return true;
        }
        let mut slot = Some(frame);
        let queued = self.live_gate.with(|gate| {
            let mut gate = gate.lock().expect("live gate");
            if gate.buffering
                && gate.conn_generation == conn_gen
                && gate.ws_generation == ws_gen
            {
                if let Some(frame) = slot.take() {
                    gate.pending.push(frame);
                }
                true
            } else {
                gate.buffering
            }
        });
        if !queued
            && let Some(frame) = slot
        {
            self.apply_frame(frame, false);
        }
        true
    }

    fn apply_frame(self, frame: WsFrame, from_replay: bool) {
        if let Some(session_id) = frame.session_id()
            && !self.same_session(session_id)
        {
            return;
        }
        if let Some(cursor) = frame.cursor()
            && event_inside_snapshot(cursor, self.business_high_water.get())
        {
            return;
        }

        let mut trigger_gap_catchup = None;
        let mut refresh_aux_session = None;
        if !from_replay
            && let Some(cursor) = frame.cursor()
        {
            let high = self.business_high_water.get();
            if cursor == high + 1 {
                self.business_high_water.set(cursor);
            } else if cursor > high + 1 {
                trigger_gap_catchup = self.selected_session.get();
            }
        }

        match frame {
            WsFrame::Subscribed { .. } => {}
            WsFrame::MessageDelta {
                session_id,
                message_id,
                text_delta,
                thinking_delta,
                tool_call_id,
                tool_args_delta,
            } => {
                self.apply_stream_delta(
                    session_id,
                    message_id,
                    &text_delta,
                    &thinking_delta,
                    &tool_call_id,
                    &tool_args_delta,
                );
            }
            WsFrame::Message {
                kind,
                session_id,
                message,
                ..
            } => {
                let is_tool = message.role == "tool";
                let err_msg = if kind == "message.error" {
                    message.error.as_ref().map(crate::model::StoredError::text)
                } else {
                    None
                };
                self.upsert_message(message);
                if let Some(err) = err_msg.filter(|s| !s.is_empty()) {
                    self.action_error.set(Some(err));
                }
                if is_tool && !from_replay {
                    refresh_aux_session = Some(session_id);
                }
            }
            WsFrame::Approval { approval, .. } => {
                self.upsert_approval(approval);
            }
            WsFrame::HandTask { hand_task, .. } => {
                self.upsert_hand_task(hand_task);
            }
            WsFrame::Error(err) => {
                let text = err.text();
                if !text.is_empty() {
                    self.action_error.set(Some(text));
                }
            }
            WsFrame::Unknown { .. } => {}
        }

        if let Some(sid) = trigger_gap_catchup
            && !self.buffering_live()
        {
            let store = self;
            go(async move {
                store.load_transcript(sid).await;
            });
        } else if let Some(sid) = refresh_aux_session {
            let conn_gen = self.connection_generation.get();
            let store = self;
            go(async move {
                store.refresh_session_aux(conn_gen, &sid).await;
            });
        }
    }

    fn apply_stream_delta(
        self,
        session_id: String,
        message_id: String,
        text_delta: &str,
        thinking_delta: &str,
        tool_call_id: &str,
        tool_args_delta: &str,
    ) {
        if !self.same_session(&session_id) {
            return;
        }
        self.messages.update(|list| {
            if let Some(existing) = list.iter_mut().find(|msg| msg.id == message_id) {
                existing.apply_stream_delta(
                    text_delta,
                    thinking_delta,
                    tool_call_id,
                    tool_args_delta,
                );
            } else {
                let mut msg = Message {
                    id: message_id,
                    session_id,
                    role: "assistant".to_owned(),
                    status: "streaming".to_owned(),
                    ..Message::default()
                };
                msg.apply_stream_delta(text_delta, thinking_delta, tool_call_id, tool_args_delta);
                list.push(msg);
            }
            sort_messages(list);
        });
        self.remember_preview();
    }

    fn upsert_message(self, message: Message) {
        if !message.session_id.is_empty() && !self.same_session(&message.session_id) {
            return;
        }
        self.messages.update(|list| {
            if let Some(slot) = list.iter_mut().find(|item| item.id == message.id) {
                *slot = message;
            } else {
                list.push(message);
            }
            sort_messages(list);
        });
        self.remember_preview();
    }

    fn upsert_agent(self, agent: Agent) {
        self.agents.update(|list| {
            if let Some(slot) = list.iter_mut().find(|item| item.id == agent.id) {
                *slot = agent;
            } else {
                list.push(agent);
            }
        });
    }

    fn upsert_approval(self, approval: Approval) {
        if !approval.session_id.is_empty() && !self.same_session(&approval.session_id) {
            return;
        }
        self.approvals.update(|list| {
            if let Some(slot) = list.iter_mut().find(|item| item.id == approval.id) {
                if approval.is_newer_than(slot) {
                    *slot = approval;
                }
            } else {
                list.push(approval);
            }
        });
    }

    fn merge_approvals(self, cards: Vec<Approval>) {
        for card in cards {
            self.upsert_approval(card);
        }
    }

    fn upsert_hand_task(self, task: HandTask) {
        if !task.session_id.is_empty() && !self.same_session(&task.session_id) {
            return;
        }
        self.hand_tasks.update(|list| {
            if let Some(slot) = list.iter_mut().find(|item| item.id == task.id) {
                *slot = task;
            } else {
                list.push(task);
            }
        });
    }

    fn subscribe(self, session_id: &str) {
        self.ws_out.with(|slot| {
            if let Some(sender) = slot {
                let _ = sender.send(WsCmd::Subscribe(session_id.to_owned()));
            }
        });
    }

    pub fn supervise(self) {
        let store = self;
        go(async move {
            loop {
                while store.socket_held.get() {
                    store.socket_label.set(LABEL_DISCONNECTED.to_owned());
                    let wake = store.socket_wake.with(|notify| Arc::clone(notify));
                    wake.notified().await;
                }
                let conn_gen = store.connection_generation.get();
                let ws_gen = store.ws_generation.get();
                let base = store.server_url.get();
                let token = store.auth_token.get();
                let (cmd_tx, cmd_rx) = unbounded_channel();
                let (ev_tx, mut ev_rx) = unbounded_channel();
                store.ws_out.replace(Some(cmd_tx));
                store.socket_label.set(LABEL_CONNECTING.to_owned());
                if let Some(session_id) = store.selected_session.get() {
                    store.subscribe(&session_id);
                }
                client::drive_socket(base, token, cmd_rx, ev_tx);

                loop {
                    let event = ev_rx.recv().await;
                    if !store.still_live(conn_gen, ws_gen) {
                        break;
                    }
                    match event {
                        Some(WsEvent::Open) => {
                            store.subscribe_failed.set(false);
                            store.socket_label.set(LABEL_CATCHING_UP.to_owned());
                            if let Some(session_id) = store.selected_session.get() {
                                store.live_subscribed.set(String::new());
                                store.begin_live_buffer();
                                store.subscribe(&session_id);
                                let again = store;
                                go(async move {
                                    again.load_transcript(session_id).await;
                                });
                            } else {
                                store.socket_label.set(LABEL_CONNECTED.to_owned());
                            }
                        }
                        Some(WsEvent::Frame(frame)) => {
                            store.accept_ws_frame(conn_gen, ws_gen, frame);
                        }
                        Some(WsEvent::Closed(reason)) => {
                            store.live_subscribed.set(String::new());
                            store
                                .socket_label
                                .set(format!("Events: disconnected ({reason})"));
                            break;
                        }
                        None => {
                            store.live_subscribed.set(String::new());
                            store.socket_label.set(LABEL_DISCONNECTED.to_owned());
                            break;
                        }
                    }
                }

                if store.ws_generation.get() == ws_gen {
                    store.ws_out.replace(None);
                    store.live_subscribed.set(String::new());
                }
                if store.socket_held.get() {
                    store.socket_label.set(LABEL_DISCONNECTED.to_owned());
                    continue;
                }
                for _ in 0..20 {
                    if !store.still_live(conn_gen, ws_gen) {
                        break;
                    }
                    timer(Duration::from_millis(100)).await;
                }
            }
        });
    }

    fn submit_key(self, session_id: &str, content: &str) -> String {
        let mut reuse = None;
        self.pending_submit.with(|pending| {
            if let Some((sess, body, key)) = pending
                && sess == session_id
                && body == content
            {
                reuse = Some(key.clone());
            }
        });
        if let Some(key) = reuse {
            return key;
        }
        self.submit_serial.update(|n| *n += 1);
        let key = format!(
            "philo-desktop-{}-{}-{}-{}",
            new_submit_nonce(),
            self.connection_generation.get(),
            session_id,
            self.submit_serial.get()
        );
        self.pending_submit.replace(Some((
            session_id.to_owned(),
            content.to_owned(),
            key.clone(),
        )));
        key
    }

    fn clear_submit(self, session_id: &str, content: &str) {
        self.pending_submit.with(|pending| {
            let matches = matches!(
                pending.as_ref(),
                Some((sess, body, _)) if sess == session_id && body == content
            );
            if matches {
                *pending = None;
            }
        });
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::model::{BusinessEventEnvelope, ContentPart};

    fn with_store(check: impl FnOnce(Store)) {
        let runtime = nsh_core::element::reactive::Runtime::default();
        let _entered = runtime.enter();
        let store = Owner::detached().run(|| Store::new_unstarted("https://api.philo.sh", "tok-cloud"));
        check(store);
    }

    #[test]
    fn switching_between_cloud_and_local_discards_stale_ws_frames_and_http_replies() {
        with_store(|store| {
            let cloud_conn = store.connection_generation.get();
            let cloud_ws = store.ws_generation.get();
            assert!(store.accept_health_reply(
                cloud_conn,
                Ok(Health {
                    status: "ok".to_owned(),
                    driver: "postgres".to_owned(),
                }),
            ));
            assert_eq!(store.connection_badge(), "Cloud");
            store.selected_agent.set(Some("cloud-agent".to_owned()));
            store.selected_session.set(Some("cloud-sess".to_owned()));
            store.business_high_water.set(7);

            let local_conn = store
                .switch_connection("http://127.0.0.1:8080", "tok-local")
                .unwrap();
            assert!(local_conn > cloud_conn);
            assert_eq!(store.selected_agent.get(), None);
            assert_eq!(store.selected_session.get(), None);
            assert_eq!(store.business_high_water.get(), 0);
            assert_eq!(store.connection_badge(), "Disconnected");

            assert!(!store.accept_agents_reply(
                cloud_conn,
                Ok(vec![Agent {
                    id: "stale-cloud-bot".to_owned(),
                    name: "Stale Cloud".to_owned(),
                    ..Agent::default()
                }]),
            ));
            assert!(store.agents.get().is_empty());

            store.selected_session.set(Some("local-sess".to_owned()));
            let stale_frame = WsFrame::parse(
                r#"{"type":"message.completed","cursor":99,"sessionId":"local-sess","message":{"id":"m-stale","sessionId":"local-sess","seq":1,"role":"assistant","status":"complete","parts":[{"kind":"text","text":"stale"}]}}"#,
            )
            .unwrap();
            assert!(!store.accept_ws_frame(cloud_conn, cloud_ws, stale_frame));
            assert!(store.messages.get().is_empty());
            assert_eq!(store.business_high_water.get(), 0);

            assert!(store.accept_health_reply(
                local_conn,
                Ok(Health {
                    status: "ok".to_owned(),
                    driver: "sqlite".to_owned(),
                }),
            ));
            assert_eq!(store.connection_badge(), "Local server");
        });
    }

    #[test]
    fn live_deltas_stream_without_moving_cursor_and_completed_frame_replaces_message() {
        with_store(|store| {
            let conn = store.connection_generation.get();
            let ws = store.ws_generation.get();
            store.selected_agent.set(Some("a-1".to_owned()));
            store.selected_session.set(Some("s-1".to_owned()));
            store.business_high_water.set(1);
            store.upsert_message(Message {
                id: "m-user".to_owned(),
                session_id: "s-1".to_owned(),
                seq: 1,
                role: "user".to_owned(),
                status: "complete".to_owned(),
                parts: vec![ContentPart::text("Hello")],
                ..Message::default()
            });

            let d1 = WsFrame::parse(
                r#"{"type":"message.delta","sessionId":"s-1","messageId":"m-asst","thinkingDelta":"Checking "}"#,
            )
            .unwrap();
            let d2 = WsFrame::parse(
                r#"{"type":"message.delta","sessionId":"s-1","messageId":"m-asst","textDelta":"World"}"#,
            )
            .unwrap();
            assert!(store.accept_ws_frame(conn, ws, d1));
            assert_eq!(store.messages.get()[1].bubble_text(), "Thinking…");
            assert!(store.streaming());
            assert_eq!(store.business_high_water.get(), 1);

            assert!(store.accept_ws_frame(conn, ws, d2));
            assert_eq!(store.messages.get()[1].display_text(), "World");
            assert_eq!(store.business_high_water.get(), 1);

            let done = WsFrame::parse(
                r#"{"type":"message.completed","cursor":2,"sessionId":"s-1","message":{"id":"m-asst","sessionId":"s-1","seq":2,"role":"assistant","status":"complete","parts":[{"kind":"thinking","thinking":{"summary":"Checking context"}},{"kind":"text","text":"World!"}]}}"#,
            )
            .unwrap();
            assert!(store.accept_ws_frame(conn, ws, done));
            assert!(!store.streaming());
            assert_eq!(store.business_high_water.get(), 2);
            assert_eq!(store.messages.get().len(), 2);
            assert_eq!(store.messages.get()[1].display_text(), "World!");
        });
    }

    #[test]
    fn nonblocking_approval_transitions_preserve_unlocked_composer_and_reject_stale_frames() {
        with_store(|store| {
            let conn = store.connection_generation.get();
            let ws = store.ws_generation.get();
            store.selected_agent.set(Some("a-1".to_owned()));
            store.selected_session.set(Some("s-1".to_owned()));
            store.business_high_water.set(2);
            store.upsert_message(Message {
                id: "m-2".to_owned(),
                session_id: "s-1".to_owned(),
                seq: 2,
                role: "assistant".to_owned(),
                status: "complete".to_owned(),
                parts: vec![ContentPart::text("Queued host action for approval.")],
                ..Message::default()
            });

            let requested = WsFrame::parse(
                r#"{"type":"approval.requested","cursor":3,"sessionId":"s-1","approval":{"id":"ap-1","sessionId":"s-1","messageId":"m-2","toolName":"host_action","actionSummary":"Run deploy check","status":"pending","updatedAt":"2026-12-08T12:00:01Z"}}"#,
            )
            .unwrap();
            store.accept_ws_frame(conn, ws, requested);
            assert_eq!(store.approvals.get().len(), 1);
            assert!(store.approvals.get()[0].can_decide());
            assert!(!store.sending.get());
            store.fill_composer("Keep chatting while approval is pending");
            assert_eq!(
                store.draft.get(),
                "Keep chatting while approval is pending"
            );
            assert_eq!(store.thread_count(), 2);

            let invalidated = WsFrame::parse(
                r#"{"type":"approval.updated","cursor":4,"sessionId":"s-1","approval":{"id":"ap-1","sessionId":"s-1","messageId":"m-2","toolName":"host_action","actionSummary":"Run deploy check","status":"invalidated","replacedBy":"ap-2","updatedAt":"2026-12-08T12:00:05Z"}}"#,
            )
            .unwrap();
            store.accept_ws_frame(conn, ws, invalidated);
            assert!(!store.approvals.get()[0].can_decide());

            let stale_pending = WsFrame::parse(
                r#"{"type":"approval.updated","cursor":5,"sessionId":"s-1","approval":{"id":"ap-1","sessionId":"s-1","messageId":"m-2","toolName":"host_action","actionSummary":"Run deploy check","status":"pending","updatedAt":"2026-12-08T12:00:02Z"}}"#,
            )
            .unwrap();
            store.accept_ws_frame(conn, ws, stale_pending);
            assert_eq!(store.approvals.get()[0].status, "invalidated");
            assert!(!store.approvals.get()[0].can_decide());
        });
    }

    #[test]
    fn expired_410_snapshot_replaces_once_and_applies_trailing_events_without_duplication() {
        with_store(|store| {
            store.selected_agent.set(Some("a-1".to_owned()));
            store.selected_session.set(Some("s-1".to_owned()));
            store.upsert_message(Message {
                id: "m-1".to_owned(),
                session_id: "s-1".to_owned(),
                seq: 1,
                role: "user".to_owned(),
                status: "complete".to_owned(),
                parts: vec![ContentPart::text("Old")],
                ..Message::default()
            });
            store.business_high_water.set(1);

            let snap = SessionSnapshot {
                session: Session {
                    id: "s-1".to_owned(),
                    taints: vec!["external_web".to_owned()],
                    high_water: 10,
                    ..Session::default()
                },
                high_water: 10,
                messages: vec![
                    Message {
                        id: "m-1".to_owned(),
                        session_id: "s-1".to_owned(),
                        seq: 1,
                        role: "user".to_owned(),
                        status: "complete".to_owned(),
                        parts: vec![ContentPart::text("Old")],
                        ..Message::default()
                    },
                    Message {
                        id: "m-2".to_owned(),
                        session_id: "s-1".to_owned(),
                        seq: 2,
                        role: "assistant".to_owned(),
                        status: "complete".to_owned(),
                        parts: vec![ContentPart::text("From snapshot")],
                        ..Message::default()
                    },
                ],
                approvals: Vec::new(),
                hand_tasks: Vec::new(),
                timers: Vec::new(),
            };

            let step = store.install_replay(EventsReplay::Expired(snap), 1, false);
            assert!(step.saw_expired);
            assert_eq!(step.next, Some(10));
            assert!(store.rebuilt_from_snapshot.get());
            assert_eq!(store.business_high_water.get(), 10);
            assert_eq!(
                store.current_session.get().unwrap().taints,
                vec!["external_web".to_owned()]
            );

            let suffix = EventsReplay::Events {
                events: vec![
                    BusinessEventEnvelope {
                        cursor: 10,
                        session_id: "s-1".to_owned(),
                        event_type: "message.completed".to_owned(),
                        payload_json: serde_json::json!({
                            "id": "m-2",
                            "sessionId": "s-1",
                            "seq": 2,
                            "role": "assistant",
                            "status": "complete",
                            "parts": [{"kind": "text", "text": "From snapshot"}]
                        }),
                        created_at: String::new(),
                    },
                    BusinessEventEnvelope {
                        cursor: 11,
                        session_id: "s-1".to_owned(),
                        event_type: "message.created".to_owned(),
                        payload_json: serde_json::json!({
                            "id": "m-3",
                            "sessionId": "s-1",
                            "seq": 3,
                            "role": "user",
                            "status": "complete",
                            "parts": [{"kind": "text", "text": "After snapshot"}]
                        }),
                        created_at: String::new(),
                    },
                ],
                high_water: 11,
            };
            let step2 = store.install_replay(suffix, 10, step.saw_expired);
            assert!(step2.saw_expired);
            assert!(store.rebuilt_from_snapshot.get());
            assert_eq!(store.business_high_water.get(), 11);
            assert_eq!(store.messages.get().len(), 3);
            assert_eq!(store.messages.get()[2].display_text(), "After snapshot");
        });
    }

    #[test]
    fn exponential_backoff_is_bounded_between_one_and_twenty_seconds() {
        assert_eq!(read_retry_delay(0), Duration::from_secs(1));
        assert_eq!(read_retry_delay(1), Duration::from_secs(2));
        assert_eq!(read_retry_delay(2), Duration::from_secs(4));
        assert_eq!(read_retry_delay(3), Duration::from_secs(8));
        assert_eq!(read_retry_delay(4), Duration::from_secs(16));
        assert_eq!(read_retry_delay(5), Duration::from_secs(20));
        assert_eq!(read_retry_delay(99), Duration::from_secs(20));
    }

    #[test]
    fn submit_keys_are_unique_across_store_restarts_but_stable_for_pending_retries() {
        let runtime = nsh_core::element::reactive::Runtime::default();
        let _entered = runtime.enter();
        let first_store =
            Owner::detached().run(|| Store::new_unstarted("http://127.0.0.1:8080", "tok"));
        let restarted_store =
            Owner::detached().run(|| Store::new_unstarted("http://127.0.0.1:8080", "tok"));

        let key1 = first_store.submit_key("sess-1", "hi");
        let retry_key1 = first_store.submit_key("sess-1", "hi");
        assert_eq!(
            key1, retry_key1,
            "retrying an unacknowledged submit must reuse the same Idempotency-Key"
        );

        let restarted_key1 = restarted_store.submit_key("sess-1", "hi");
        assert_ne!(
            key1, restarted_key1,
            "a restarted desktop store must not collide with Idempotency-Keys from a prior launch"
        );

        first_store.clear_submit("sess-1", "hi");
        let next_key = first_store.submit_key("sess-1", "hi");
        assert_ne!(
            key1, next_key,
            "a subsequent identical message after completion must use a fresh Idempotency-Key"
        );
    }

    #[test]
    fn disconnect_clears_session_data_and_endpoint_secret_is_preserved_on_update() {
        with_store(|store| {
            store.endpoints.set(vec![ModelEndpoint {
                id: "magpie".to_owned(),
                label: "Magpie".to_owned(),
                api_key_secret_id: "ep-magpie-key".to_owned(),
                ..ModelEndpoint::default()
            }]);
            assert_eq!(store.existing_endpoint_secret_id("magpie"), "ep-magpie-key");
            assert_eq!(store.existing_endpoint_secret_id("other"), "");

            store.agents.set(vec![Agent {
                id: "a-1".to_owned(),
                name: "Bot".to_owned(),
                ..Agent::default()
            }]);
            store.selected_agent.set(Some("a-1".to_owned()));
            store.selected_session.set(Some("s-1".to_owned()));
            store.upsert_message(Message {
                id: "m-1".to_owned(),
                session_id: "s-1".to_owned(),
                seq: 1,
                role: "user".to_owned(),
                status: "complete".to_owned(),
                parts: vec![ContentPart::text("hello")],
                ..Message::default()
            });
            assert_eq!(store.thread_count(), 1);

            store.disconnect_and_clear_token();
            assert!(store.auth_token.get().is_empty());
            assert!(store.agents.get().is_empty());
            assert!(store.messages.get().is_empty());
            assert!(store.endpoints.get().is_empty());
            assert_eq!(store.thread_count(), 0);
        });
    }

    #[test]
    fn settings_endpoint_editor_prefills_and_escape_closes_dialog_before_settings() {
        with_store(|store| {
            store.route.set(Route::Settings);
            store.settings_tab.set(SettingsTab::Models);
            let existing = ModelEndpoint {
                id: "magpie".to_owned(),
                label: "Magpie".to_owned(),
                dialect: DIALECT_OPENAI_RESPONSES.to_owned(),
                base_url: "http://127.0.0.1:3425/v1".to_owned(),
                session_header_name: "X-Session-Id".to_owned(),
                allow_plain_http: true,
                ..ModelEndpoint::default()
            };
            store.open_edit_endpoint(&existing);
            assert!(store.endpoint_editor_open.get());
            assert_eq!(store.endpoint_editing_id.get().as_deref(), Some("magpie"));
            assert_eq!(store.ep_label.get(), "Magpie");
            assert_eq!(store.ep_base_url.get(), "http://127.0.0.1:3425/v1");
            assert!(store.ep_allow_http.get());
            assert!(store.ep_api_key.get().is_empty());

            store.dismiss_top();
            assert!(!store.endpoint_editor_open.get());
            assert_eq!(store.route.get(), Route::Settings);

            store.dismiss_top();
            assert_eq!(store.route.get(), Route::Chat);

            store.open_new_endpoint();
            assert!(store.endpoint_editor_open.get());
            assert!(store.endpoint_editing_id.get().is_none());
            assert!(store.ep_label.get().is_empty());
            assert!(!store.ep_allow_http.get());
        });
    }
}
