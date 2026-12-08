use std::collections::HashMap;

use serde::de::DeserializeOwned;
use serde::{Deserialize, Serialize};
use serde_json::Value;

pub const DEFAULT_SERVER: &str = "http://127.0.0.1:8080";
pub const ROLE_BRAIN_PRIMARY: &str = "brain.primary";
pub const DIALECT_ANTHROPIC_MESSAGES: &str = "anthropic-messages";
pub const DIALECT_OPENAI_RESPONSES: &str = "openai-responses";
pub const DIALECT_OPENAI_CHAT: &str = "openai-chat";
pub const SUPPORTED_DIALECTS: [&str; 3] = [
    DIALECT_ANTHROPIC_MESSAGES,
    DIALECT_OPENAI_RESPONSES,
    DIALECT_OPENAI_CHAT,
];

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Health {
    #[serde(default)]
    pub status: String,
    #[serde(default)]
    pub driver: String,
}

impl Health {
    pub fn is_ok(&self) -> bool {
        self.status == "ok"
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Agent {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub owner_id: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub instructions: String,
    #[serde(default)]
    pub default_model_id: String,
    #[serde(default)]
    pub sandbox_driver: String,
    #[serde(default)]
    pub coding_driver: String,
    #[serde(default)]
    pub created_at: String,
    #[serde(default)]
    pub updated_at: String,
}

impl Agent {
    pub fn shape(&self) -> u8 {
        let key = if self.id.trim().is_empty() {
            self.name.trim()
        } else {
            self.id.trim()
        };
        let mut hash: u32 = 2_166_136_261;
        for byte in key.bytes() {
            hash ^= u32::from(byte);
            hash = hash.wrapping_mul(16_777_619);
        }
        (hash % 4) as u8
    }

    pub fn matches_query(&self, query: &str, preview: &str) -> bool {
        let needle = query.trim().to_lowercase();
        if needle.is_empty() {
            return true;
        }
        self.name.to_lowercase().contains(&needle)
            || self.default_model_id.to_lowercase().contains(&needle)
            || preview.to_lowercase().contains(&needle)
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct AgentWriteRequest {
    pub name: String,
    pub instructions: String,
    pub default_model_id: String,
    pub sandbox_driver: String,
    pub coding_driver: String,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Session {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub owner_id: String,
    #[serde(default)]
    pub agent_id: String,
    #[serde(default)]
    pub is_default: bool,
    #[serde(default)]
    pub taints: Vec<String>,
    #[serde(default)]
    pub active_checkpoint_seq: i64,
    #[serde(default)]
    pub high_water: i64,
    #[serde(default)]
    pub created_at: String,
    #[serde(default)]
    pub updated_at: String,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ThinkingPart {
    #[serde(default)]
    pub summary: String,
    #[serde(default)]
    pub source_dialect: String,
    #[serde(default)]
    pub upstream_model: String,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ToolCallPart {
    #[serde(default)]
    pub call_id: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub arguments_json: String,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ToolResultPart {
    #[serde(default)]
    pub call_id: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub output: String,
    #[serde(default)]
    pub is_error: bool,
    #[serde(default)]
    pub exempt_from_clearing: bool,
    #[serde(default)]
    pub byte_size: usize,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ImagePart {
    #[serde(default)]
    pub media_type: String,
    #[serde(default)]
    pub url: String,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ContentPart {
    #[serde(default)]
    pub kind: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub text: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub thinking: Option<ThinkingPart>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub tool_call: Option<ToolCallPart>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub tool_result: Option<ToolResultPart>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub image: Option<ImagePart>,
}

impl ContentPart {
    pub fn text(value: impl Into<String>) -> Self {
        Self {
            kind: "text".to_owned(),
            text: value.into(),
            ..Self::default()
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct StoredError {
    #[serde(default)]
    pub code: String,
    #[serde(default)]
    pub message: String,
}

impl StoredError {
    pub fn text(&self) -> String {
        match (self.code.trim().is_empty(), self.message.trim().is_empty()) {
            (false, false) => format!("{}: {}", self.code.trim(), self.message.trim()),
            (false, true) => self.code.trim().to_owned(),
            (true, false) => self.message.trim().to_owned(),
            (true, true) => String::new(),
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct ToolActivitySummary {
    pub id: String,
    pub kind: String,
    pub title: String,
    pub status: String,
    pub detail: String,
    pub is_error: bool,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Message {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub session_id: String,
    #[serde(default)]
    pub owner_id: String,
    #[serde(default)]
    pub turn_id: String,
    #[serde(default)]
    pub seq: i64,
    #[serde(default)]
    pub role: String,
    #[serde(default)]
    pub status: String,
    #[serde(default)]
    pub parts: Vec<ContentPart>,
    #[serde(default)]
    pub upstream_model: String,
    #[serde(default)]
    pub error: Option<StoredError>,
    #[serde(default)]
    pub metadata: HashMap<String, String>,
    #[serde(default)]
    pub created_at: String,
    #[serde(default)]
    pub updated_at: String,
}

impl Message {
    pub fn is_user(&self) -> bool {
        self.role == "user"
    }

    pub fn is_streaming(&self) -> bool {
        self.role == "assistant" && self.status == "streaming"
    }

    pub fn has_tool_calls(&self) -> bool {
        self.parts.iter().any(|part| part.kind == "tool_call")
    }

    pub fn thinking_summary(&self) -> String {
        let mut out = String::new();
        for part in &self.parts {
            if part.kind == "thinking"
                && let Some(thinking) = &part.thinking
                && !thinking.summary.trim().is_empty()
            {
                if !out.is_empty() {
                    out.push('\n');
                }
                out.push_str(thinking.summary.trim());
            }
        }
        out
    }

    pub fn display_text(&self) -> String {
        let mut out = String::new();
        for part in &self.parts {
            if part.kind == "text" && !part.text.is_empty() {
                if !out.is_empty() && !out.ends_with('\n') && !part.text.starts_with('\n') {
                    out.push_str("\n\n");
                }
                out.push_str(&part.text);
            }
        }
        if let Some(error) = &self.error {
            let err_text = error.text();
            if !err_text.is_empty() {
                if out.trim().is_empty() {
                    out = err_text;
                } else {
                    out.push_str("\n\n");
                    out.push_str(&err_text);
                }
            }
        }
        if out.trim().is_empty() && self.status == "canceled" {
            return "Generation canceled".to_owned();
        }
        out
    }

    pub fn bubble_text(&self) -> String {
        let text = self.display_text();
        if !text.trim().is_empty() {
            return text;
        }
        if self.is_streaming() {
            if !self.thinking_summary().is_empty() {
                return "Thinking…".to_owned();
            }
            if self.has_tool_calls() {
                return "Running tool…".to_owned();
            }
            return "Streaming…".to_owned();
        }
        let tool_names: Vec<&str> = self
            .parts
            .iter()
            .filter_map(|part| {
                if part.kind == "tool_call" {
                    part.tool_call.as_ref().map(|tc| tc.name.trim())
                } else {
                    None
                }
            })
            .filter(|name| !name.is_empty())
            .collect();
        if !tool_names.is_empty() {
            return format!("Requested {}", tool_names.join(", "));
        }
        if !self.thinking_summary().is_empty() {
            return self.thinking_summary();
        }
        String::new()
    }

    pub fn is_visible_in_thread(&self) -> bool {
        match self.role.as_str() {
            "user" | "system" => !self.display_text().trim().is_empty(),
            "assistant" => !self.bubble_text().trim().is_empty(),
            _ => false,
        }
    }

    pub fn source_badge(&self) -> Option<&'static str> {
        match self.metadata.get("source").map(String::as_str) {
            Some("timer_fired") => Some("Timer"),
            Some("approval_executed") => Some("Approved tool"),
            Some("hand_task_completed") => Some("Coding hand"),
            _ => None,
        }
    }

    pub fn tool_activities(&self) -> Vec<ToolActivitySummary> {
        let mut items = Vec::new();
        for (idx, part) in self.parts.iter().enumerate() {
            match part.kind.as_str() {
                "thinking" => {
                    if let Some(thinking) = &part.thinking
                        && !thinking.summary.trim().is_empty()
                    {
                        items.push(ToolActivitySummary {
                            id: format!("{}:thinking:{idx}", self.id),
                            kind: "thinking".to_owned(),
                            title: "Thinking".to_owned(),
                            status: if self.is_streaming() {
                                "streaming".to_owned()
                            } else {
                                "complete".to_owned()
                            },
                            detail: thinking.summary.trim().to_owned(),
                            is_error: false,
                        });
                    }
                }
                "tool_call" => {
                    if let Some(tc) = &part.tool_call {
                        let call_key = if tc.call_id.is_empty() {
                            idx.to_string()
                        } else {
                            tc.call_id.clone()
                        };
                        items.push(ToolActivitySummary {
                            id: format!("{}:call:{call_key}", self.id),
                            kind: "tool_call".to_owned(),
                            title: if tc.name.trim().is_empty() {
                                "tool_call".to_owned()
                            } else {
                                tc.name.clone()
                            },
                            status: if self.is_streaming() {
                                "streaming".to_owned()
                            } else {
                                "called".to_owned()
                            },
                            detail: tc.arguments_json.clone(),
                            is_error: false,
                        });
                    }
                }
                "tool_result" => {
                    if let Some(tr) = &part.tool_result {
                        let call_key = if tr.call_id.is_empty() {
                            idx.to_string()
                        } else {
                            tr.call_id.clone()
                        };
                        items.push(ToolActivitySummary {
                            id: format!("{}:result:{call_key}", self.id),
                            kind: "tool_result".to_owned(),
                            title: if tr.name.trim().is_empty() {
                                "tool_result".to_owned()
                            } else {
                                tr.name.clone()
                            },
                            status: if tr.is_error {
                                "error".to_owned()
                            } else {
                                "completed".to_owned()
                            },
                            detail: tr.output.clone(),
                            is_error: tr.is_error,
                        });
                    }
                }
                _ => {}
            }
        }
        items
    }

    pub fn apply_stream_delta(
        &mut self,
        text_delta: &str,
        thinking_delta: &str,
        tool_call_id: &str,
        tool_args_delta: &str,
    ) {
        if self.role.is_empty() {
            self.role = "assistant".to_owned();
        }
        if self.status.is_empty() {
            self.status = "streaming".to_owned();
        }
        if !text_delta.is_empty() {
            if let Some(last) = self.parts.last_mut()
                && last.kind == "text"
            {
                last.text.push_str(text_delta);
            } else {
                self.parts.push(ContentPart::text(text_delta));
            }
        }
        if !thinking_delta.is_empty() {
            if let Some(last) = self.parts.last_mut()
                && last.kind == "thinking"
                && let Some(thinking) = &mut last.thinking
            {
                thinking.summary.push_str(thinking_delta);
            } else {
                self.parts.push(ContentPart {
                    kind: "thinking".to_owned(),
                    thinking: Some(ThinkingPart {
                        summary: thinking_delta.to_owned(),
                        ..ThinkingPart::default()
                    }),
                    ..ContentPart::default()
                });
            }
        }
        if !tool_call_id.is_empty() || !tool_args_delta.is_empty() {
            let existing = self.parts.iter_mut().rev().find(|part| {
                part.kind == "tool_call"
                    && part.tool_call.as_ref().is_some_and(|tc| {
                        tool_call_id.is_empty() || tc.call_id == tool_call_id
                    })
            });
            if let Some(part) = existing
                && let Some(tc) = &mut part.tool_call
            {
                if tc.call_id.is_empty() && !tool_call_id.is_empty() {
                    tc.call_id = tool_call_id.to_owned();
                }
                tc.arguments_json.push_str(tool_args_delta);
            } else {
                self.parts.push(ContentPart {
                    kind: "tool_call".to_owned(),
                    tool_call: Some(ToolCallPart {
                        call_id: tool_call_id.to_owned(),
                        name: "tool".to_owned(),
                        arguments_json: tool_args_delta.to_owned(),
                    }),
                    ..ContentPart::default()
                });
            }
        }
    }
}

pub fn session_activities(messages: &[Message]) -> Vec<ToolActivitySummary> {
    let mut results_by_call: HashMap<String, &ToolResultPart> = HashMap::new();
    for msg in messages {
        for part in &msg.parts {
            if part.kind == "tool_result"
                && let Some(tr) = &part.tool_result
                && !tr.call_id.is_empty()
            {
                results_by_call.insert(tr.call_id.clone(), tr);
            }
        }
    }
    let mut paired_calls = HashMap::<String, bool>::new();
    let mut out = Vec::new();
    for msg in messages {
        for item in msg.tool_activities() {
            if item.kind == "tool_call" {
                let call_id = item
                    .id
                    .split(":call:")
                    .nth(1)
                    .unwrap_or("")
                    .to_owned();
                if let Some(tr) = results_by_call.get(&call_id) {
                    paired_calls.insert(call_id, true);
                    let status = if tr.is_error {
                        "error".to_owned()
                    } else if tr.output.contains("deferred_for_approval") {
                        "awaiting approval".to_owned()
                    } else {
                        "completed".to_owned()
                    };
                    let detail = if item.detail.trim().is_empty() {
                        tr.output.clone()
                    } else if tr.output.trim().is_empty() {
                        item.detail.clone()
                    } else {
                        format!("Args: {}\nResult: {}", item.detail, tr.output)
                    };
                    out.push(ToolActivitySummary {
                        id: item.id,
                        kind: "tool".to_owned(),
                        title: item.title,
                        status,
                        detail,
                        is_error: tr.is_error,
                    });
                } else {
                    out.push(item);
                }
            } else if item.kind == "tool_result" {
                let call_id = item.id.split(":result:").nth(1).unwrap_or("");
                if !paired_calls.contains_key(call_id) {
                    out.push(item);
                }
            } else {
                out.push(item);
            }
        }
    }
    out
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Approval {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub owner_id: String,
    #[serde(default)]
    pub session_id: String,
    #[serde(default)]
    pub run_id: String,
    #[serde(default)]
    pub message_id: String,
    #[serde(default)]
    pub tool_call_id: String,
    #[serde(default)]
    pub tool_name: String,
    #[serde(default)]
    pub action_summary: String,
    #[serde(default)]
    pub arguments_json: String,
    #[serde(default)]
    pub arguments_hash: String,
    #[serde(default)]
    pub requester_actor: String,
    #[serde(default)]
    pub status: String,
    #[serde(default)]
    pub replaced_by: Option<String>,
    #[serde(default)]
    pub decided_by: String,
    #[serde(default)]
    pub decided_at: Option<String>,
    #[serde(default)]
    pub created_at: String,
    #[serde(default)]
    pub updated_at: String,
}

impl Approval {
    pub fn is_pending(&self) -> bool {
        self.status == "pending"
    }

    pub fn can_decide(&self) -> bool {
        self.is_pending()
            && self
                .replaced_by
                .as_deref()
                .map(str::trim)
                .unwrap_or("")
                .is_empty()
            && (!self.action_summary.trim().is_empty() || !self.tool_name.trim().is_empty())
    }

    pub fn is_newer_than(&self, current: &Approval) -> bool {
        match (
            rfc3339_nanos(&self.updated_at),
            rfc3339_nanos(&current.updated_at),
        ) {
            (Some(next), Some(prev)) if next != prev => next > prev,
            (Some(_), None) => true,
            (None, Some(_)) => false,
            _ => approval_status_rank(&self.status) > approval_status_rank(&current.status),
        }
    }
}

fn approval_status_rank(status: &str) -> u8 {
    match status {
        "pending" => 1,
        "approved" | "rejected" | "invalidated" => 2,
        "executed" => 3,
        _ => 0,
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct HandTask {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub owner_id: String,
    #[serde(default)]
    pub session_id: String,
    #[serde(default)]
    pub run_id: String,
    #[serde(default)]
    pub slot: String,
    #[serde(default)]
    pub driver: String,
    #[serde(default)]
    pub external_task_id: String,
    #[serde(default)]
    pub last_cursor: String,
    #[serde(default)]
    pub status: String,
    #[serde(default)]
    pub summary: String,
    #[serde(default)]
    pub result_json: String,
    #[serde(default)]
    pub created_at: String,
    #[serde(default)]
    pub updated_at: String,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct Timer {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub owner_id: String,
    #[serde(default)]
    pub session_id: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub cron_expr: String,
    #[serde(default)]
    pub next_fire_at: String,
    #[serde(default)]
    pub prompt: String,
    #[serde(default)]
    pub enabled: bool,
    #[serde(default)]
    pub last_fired_at: Option<String>,
    #[serde(default)]
    pub created_at: String,
    #[serde(default)]
    pub updated_at: String,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct CreateTimerRequest {
    pub name: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub cron_expr: String,
    #[serde(skip_serializing_if = "is_zero_i64")]
    pub delay_seconds: i64,
    pub prompt: String,
}

fn is_zero_i64(value: &i64) -> bool {
    *value <= 0
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ModelEndpoint {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub owner_id: String,
    #[serde(default)]
    pub label: String,
    #[serde(default)]
    pub dialect: String,
    #[serde(default)]
    pub base_url: String,
    #[serde(default)]
    pub api_key_secret_id: String,
    #[serde(default)]
    pub static_headers: HashMap<String, String>,
    #[serde(default)]
    pub session_header_name: String,
    #[serde(default)]
    pub allow_plain_http: bool,
    #[serde(default)]
    pub created_at: String,
    #[serde(default)]
    pub updated_at: String,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct CreateModelEndpointRequest {
    #[serde(skip_serializing_if = "String::is_empty")]
    pub id: String,
    pub label: String,
    pub dialect: String,
    pub base_url: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub api_key_secret_id: String,
    #[serde(skip_serializing_if = "String::is_empty")]
    pub session_header_name: String,
    pub allow_plain_http: bool,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ModelCapabilities {
    #[serde(default)]
    pub context_window: i64,
    #[serde(default)]
    pub max_output_tokens: i64,
    #[serde(default)]
    pub supports_vision: bool,
    #[serde(default)]
    pub supports_tools: bool,
    #[serde(default)]
    pub reasoning_levels: Vec<String>,
    #[serde(default)]
    pub kind: String,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct DiscoveredModel {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub display_name: String,
    #[serde(default)]
    pub owned_by: String,
    #[serde(default)]
    pub capabilities: ModelCapabilities,
}

impl DiscoveredModel {
    pub fn label(&self) -> &str {
        if self.display_name.trim().is_empty() {
            &self.id
        } else {
            &self.display_name
        }
    }
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct RoleBinding {
    #[serde(default)]
    pub owner_id: String,
    #[serde(default)]
    pub role: String,
    #[serde(default)]
    pub endpoint_id: String,
    #[serde(default)]
    pub model_id: String,
    #[serde(default)]
    pub updated_at: String,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct HandsCatalog {
    #[serde(default)]
    pub sandbox_drivers: Vec<String>,
    #[serde(default)]
    pub coding_drivers: Vec<String>,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct MemoryFile {
    #[serde(default)]
    pub path: String,
    #[serde(default)]
    pub owner_id: String,
    #[serde(default)]
    pub agent_id: String,
    #[serde(default)]
    pub layer: String,
    #[serde(default)]
    pub content: String,
    #[serde(default)]
    pub version: i64,
    #[serde(default)]
    pub updated_at: String,
}

#[derive(Clone, Debug, PartialEq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct MemoryChunk {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub file_path: String,
    #[serde(default)]
    pub layer: String,
    #[serde(default)]
    pub chunk_index: i64,
    #[serde(default)]
    pub context_prefix: String,
    #[serde(default)]
    pub content: String,
    #[serde(default)]
    pub updated_at: String,
}

#[derive(Clone, Debug, PartialEq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ScoredMemoryChunk {
    #[serde(default)]
    pub chunk: MemoryChunk,
    #[serde(default)]
    pub lexical_rank: i64,
    #[serde(default)]
    pub vector_rank: i64,
    #[serde(default)]
    pub rrf_score: f64,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct SessionSnapshot {
    #[serde(default)]
    pub session: Session,
    #[serde(default)]
    pub high_water: i64,
    #[serde(default)]
    pub messages: Vec<Message>,
    #[serde(default)]
    pub approvals: Vec<Approval>,
    #[serde(default)]
    pub hand_tasks: Vec<HandTask>,
    #[serde(default)]
    pub timers: Vec<Timer>,
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PostMessageResponse {
    #[serde(default)]
    pub turn_id: String,
    #[serde(default)]
    pub replayed: bool,
    #[serde(default)]
    pub message: Message,
    #[serde(default)]
    pub cursor: i64,
}

#[derive(Clone, Debug, PartialEq, Default, Deserialize, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct BusinessEventEnvelope {
    #[serde(default)]
    pub cursor: i64,
    #[serde(default)]
    pub session_id: String,
    #[serde(default)]
    pub event_type: String,
    #[serde(default)]
    pub payload_json: Value,
    #[serde(default)]
    pub created_at: String,
}

impl BusinessEventEnvelope {
    pub fn into_frame(&self) -> Result<WsFrame, String> {
        match self.event_type.as_str() {
            "message.created" | "message.completed" | "message.canceled" | "message.error" => {
                let mut message: Message = serde_json::from_value(self.payload_json.clone())
                    .map_err(|err| format!("invalid message event payload: {err}"))?;
                if message.session_id.is_empty() {
                    message.session_id = self.session_id.clone();
                }
                Ok(WsFrame::Message {
                    kind: self.event_type.clone(),
                    cursor: self.cursor,
                    session_id: self.session_id.clone(),
                    message,
                })
            }
            "approval.requested" | "approval.updated" => {
                let mut approval: Approval = serde_json::from_value(self.payload_json.clone())
                    .map_err(|err| format!("invalid approval event payload: {err}"))?;
                if approval.session_id.is_empty() {
                    approval.session_id = self.session_id.clone();
                }
                Ok(WsFrame::Approval {
                    kind: self.event_type.clone(),
                    cursor: self.cursor,
                    session_id: self.session_id.clone(),
                    approval,
                })
            }
            "hand_task.updated" => {
                let mut hand_task: HandTask = serde_json::from_value(self.payload_json.clone())
                    .map_err(|err| format!("invalid handTask event payload: {err}"))?;
                if hand_task.session_id.is_empty() {
                    hand_task.session_id = self.session_id.clone();
                }
                Ok(WsFrame::HandTask {
                    cursor: self.cursor,
                    session_id: self.session_id.clone(),
                    hand_task,
                })
            }
            other => Ok(WsFrame::Unknown {
                kind: other.to_owned(),
                cursor: self.cursor,
                session_id: self.session_id.clone(),
            }),
        }
    }
}

#[derive(Clone, Debug, PartialEq)]
pub enum EventsReplay {
    Events {
        events: Vec<BusinessEventEnvelope>,
        high_water: i64,
    },
    Expired(SessionSnapshot),
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum WsFrame {
    Subscribed {
        session_id: String,
    },
    MessageDelta {
        session_id: String,
        message_id: String,
        text_delta: String,
        thinking_delta: String,
        tool_call_id: String,
        tool_args_delta: String,
    },
    Message {
        kind: String,
        cursor: i64,
        session_id: String,
        message: Message,
    },
    Approval {
        kind: String,
        cursor: i64,
        session_id: String,
        approval: Approval,
    },
    HandTask {
        cursor: i64,
        session_id: String,
        hand_task: HandTask,
    },
    Error(StoredError),
    Unknown {
        kind: String,
        cursor: i64,
        session_id: String,
    },
}

impl WsFrame {
    pub fn parse(raw: &str) -> Result<Self, String> {
        let value: Value = serde_json::from_str(raw).map_err(|err| err.to_string())?;
        let kind = value
            .get("type")
            .or_else(|| value.get("eventType"))
            .and_then(Value::as_str)
            .unwrap_or("")
            .to_owned();
        if value.get("payloadJson").is_some() && value.get("eventType").is_some() {
            let env: BusinessEventEnvelope =
                serde_json::from_value(value).map_err(|err| err.to_string())?;
            return env.into_frame();
        }
        let cursor = value.get("cursor").and_then(Value::as_i64).unwrap_or(0);
        let session_id = optional_str(&value, &["sessionId", "session_id"]);
        match kind.as_str() {
            "subscribed" => Ok(Self::Subscribed { session_id }),
            "message.delta" => {
                let message_id = required_str(&value, &["messageId", "message_id"])?;
                if session_id.is_empty() {
                    return Err("missing sessionId".to_owned());
                }
                Ok(Self::MessageDelta {
                    session_id,
                    message_id,
                    text_delta: optional_str(&value, &["textDelta", "text", "delta"]),
                    thinking_delta: optional_str(&value, &["thinkingDelta"]),
                    tool_call_id: optional_str(&value, &["toolCallId"]),
                    tool_args_delta: optional_str(&value, &["toolArgsDelta"]),
                })
            }
            "message.created" | "message.completed" | "message.canceled" | "message.error" => {
                let mut message: Message = parse_nested(&value, "message")?;
                if message.session_id.is_empty() {
                    message.session_id = session_id.clone();
                }
                let effective_session = if session_id.is_empty() {
                    message.session_id.clone()
                } else {
                    session_id
                };
                Ok(Self::Message {
                    kind,
                    cursor,
                    session_id: effective_session,
                    message,
                })
            }
            "approval.requested" | "approval.updated" => {
                let mut approval: Approval = parse_nested(&value, "approval")?;
                if approval.session_id.is_empty() {
                    approval.session_id = session_id.clone();
                }
                let effective_session = if session_id.is_empty() {
                    approval.session_id.clone()
                } else {
                    session_id
                };
                Ok(Self::Approval {
                    kind,
                    cursor,
                    session_id: effective_session,
                    approval,
                })
            }
            "hand_task.updated" => {
                let mut hand_task: HandTask = parse_nested(&value, "handTask")?;
                if hand_task.session_id.is_empty() {
                    hand_task.session_id = session_id.clone();
                }
                let effective_session = if session_id.is_empty() {
                    hand_task.session_id.clone()
                } else {
                    session_id
                };
                Ok(Self::HandTask {
                    cursor,
                    session_id: effective_session,
                    hand_task,
                })
            }
            "error" => {
                let err: StoredError = parse_nested(&value, "error").unwrap_or_default();
                Ok(Self::Error(err))
            }
            other => Ok(Self::Unknown {
                kind: other.to_owned(),
                cursor,
                session_id,
            }),
        }
    }

    pub fn cursor(&self) -> Option<i64> {
        let raw = match self {
            Self::Message { cursor, .. }
            | Self::Approval { cursor, .. }
            | Self::HandTask { cursor, .. }
            | Self::Unknown { cursor, .. } => *cursor,
            Self::Subscribed { .. } | Self::MessageDelta { .. } | Self::Error(_) => 0,
        };
        (raw > 0).then_some(raw)
    }

    pub fn session_id(&self) -> Option<&str> {
        let value = match self {
            Self::Subscribed { session_id }
            | Self::MessageDelta { session_id, .. }
            | Self::Message { session_id, .. }
            | Self::Approval { session_id, .. }
            | Self::HandTask { session_id, .. }
            | Self::Unknown { session_id, .. } => session_id.as_str(),
            Self::Error(_) => "",
        };
        (!value.is_empty()).then_some(value)
    }
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum ThreadEntry {
    Message(Message),
    Approval(Approval),
}

impl ThreadEntry {
    pub fn key(&self) -> String {
        match self {
            Self::Message(msg) => format!("msg:{}", msg.id),
            Self::Approval(ap) => format!("approval:{}", ap.id),
        }
    }
}

pub fn build_thread_entries(messages: &[Message], approvals: &[Approval]) -> Vec<ThreadEntry> {
    let mut by_message: HashMap<&str, Vec<&Approval>> = HashMap::new();
    let mut unmatched = Vec::new();
    let visible_ids: std::collections::HashSet<&str> = messages
        .iter()
        .filter(|msg| msg.is_visible_in_thread() && !msg.id.is_empty())
        .map(|msg| msg.id.as_str())
        .collect();
    for approval in approvals {
        if !approval.message_id.is_empty() && visible_ids.contains(approval.message_id.as_str()) {
            by_message
                .entry(approval.message_id.as_str())
                .or_default()
                .push(approval);
        } else {
            unmatched.push(approval);
        }
    }
    let mut entries = Vec::with_capacity(messages.len() + approvals.len());
    for msg in messages {
        if !msg.is_visible_in_thread() {
            continue;
        }
        entries.push(ThreadEntry::Message(msg.clone()));
        if let Some(attached) = by_message.remove(msg.id.as_str()) {
            for approval in attached {
                entries.push(ThreadEntry::Approval(approval.clone()));
            }
        }
    }
    for approval in unmatched {
        entries.push(ThreadEntry::Approval(approval.clone()));
    }
    entries
}

#[derive(Clone, Debug, PartialEq, Eq, Default, Deserialize)]
struct ErrorEnvelope {
    #[serde(default)]
    error: StoredError,
}

pub fn normalize_base(base: &str) -> Result<String, String> {
    let mut base = base.trim().trim_end_matches('/').to_owned();
    if !(base.starts_with("http://") || base.starts_with("https://")) {
        return Err("Server URL must start with http:// or https://".to_owned());
    }
    if let Some(stripped) = base.strip_suffix("/v1") {
        base = stripped.trim_end_matches('/').to_owned();
    }
    let after_scheme = base
        .strip_prefix("https://")
        .or_else(|| base.strip_prefix("http://"))
        .unwrap_or("");
    if after_scheme.trim().is_empty() {
        return Err("Server URL is missing a host".to_owned());
    }
    Ok(base)
}

pub fn server_host_label(server_url: &str) -> String {
    let Ok(base) = normalize_base(server_url) else {
        return server_url.trim().to_owned();
    };
    base.strip_prefix("https://")
        .or_else(|| base.strip_prefix("http://"))
        .unwrap_or(&base)
        .to_owned()
}

pub fn server_connection_badge(server_url: &str, connected: bool) -> &'static str {
    if !connected {
        return "Disconnected";
    }
    let Ok(base) = normalize_base(server_url) else {
        return "Disconnected";
    };
    let Some(rest) = base.strip_prefix("https://") else {
        return "Local server";
    };
    let authority = rest.split('/').next().unwrap_or("");
    let host = extract_host(authority);
    if is_local_or_lan_host(&host) {
        "Local server"
    } else {
        "Cloud"
    }
}

fn extract_host(authority: &str) -> String {
    let trimmed = authority.trim().to_lowercase();
    if let Some(bracketed) = trimmed.strip_prefix('[')
        && let Some((inside, _)) = bracketed.split_once(']')
    {
        return inside.to_owned();
    }
    trimmed
        .split(':')
        .next()
        .unwrap_or("")
        .to_owned()
}

fn is_local_or_lan_host(host: &str) -> bool {
    if host.is_empty()
        || host == "localhost"
        || host == "::1"
        || host == "0.0.0.0"
        || host.ends_with(".localhost")
        || host.ends_with(".local")
        || host.ends_with(".lan")
    {
        return true;
    }
    let octets: Vec<u8> = host
        .split('.')
        .filter_map(|part| part.parse::<u8>().ok())
        .collect();
    if octets.len() == 4 {
        return octets[0] == 127
            || octets[0] == 10
            || (octets[0] == 192 && octets[1] == 168)
            || (octets[0] == 172 && (16..=31).contains(&octets[1]))
            || (octets[0] == 169 && octets[1] == 254);
    }
    false
}

pub fn endpoint(base: &str, path: &str) -> Result<String, String> {
    Ok(format!("{}{path}", normalize_base(base)?))
}

pub fn endpoint_query(base: &str, path: &str, pairs: &[(&str, &str)]) -> Result<String, String> {
    let root = endpoint(base, path)?;
    if pairs.is_empty() {
        return Ok(root);
    }
    let encoded: Vec<String> = pairs
        .iter()
        .map(|(k, v)| format!("{}={}", percent_encode(k), percent_encode(v)))
        .collect();
    Ok(format!("{root}?{}", encoded.join("&")))
}

pub fn events_url(base: &str) -> Result<String, String> {
    let http = endpoint(base, "/v1/events")?;
    if let Some(rest) = http.strip_prefix("https://") {
        Ok(format!("wss://{rest}"))
    } else if let Some(rest) = http.strip_prefix("http://") {
        Ok(format!("ws://{rest}"))
    } else {
        Err("Server URL must start with http:// or https://".to_owned())
    }
}

pub fn explain_http(status: u16, body: &str) -> String {
    if let Ok(envelope) = serde_json::from_str::<ErrorEnvelope>(body) {
        let text = envelope.error.text();
        if !text.is_empty() {
            return text;
        }
    }
    let trimmed = body.trim();
    if trimmed.is_empty() {
        format!("HTTP {status}")
    } else {
        format!("HTTP {status}: {trimmed}")
    }
}

pub fn parse_json(body: &str) -> Result<Value, String> {
    if body.trim().is_empty() {
        return Ok(Value::Null);
    }
    serde_json::from_str(body).map_err(|err| format!("invalid JSON response: {err}"))
}

pub fn parse_list<T: DeserializeOwned>(value: &Value, key: &str) -> Result<Vec<T>, String> {
    let list = if value.is_array() {
        value
    } else if let Some(found) = value.get(key).filter(|item| item.is_array()) {
        found
    } else if let Some(found) = value.get("items").filter(|item| item.is_array()) {
        found
    } else {
        return Err(format!("expected list {key}"));
    };
    serde_json::from_value(list.clone()).map_err(|err| format!("could not decode {key}: {err}"))
}

pub fn parse_nested<T: DeserializeOwned>(value: &Value, key: &str) -> Result<T, String> {
    let target = value
        .get(key)
        .filter(|item| item.is_object())
        .unwrap_or(value);
    serde_json::from_value(target.clone()).map_err(|err| format!("could not decode {key}: {err}"))
}

pub fn parse_snapshot(value: &Value) -> Result<SessionSnapshot, String> {
    let mut snap: SessionSnapshot = serde_json::from_value(value.clone())
        .map_err(|err| format!("could not decode snapshot: {err}"))?;
    if snap.high_water == 0 && snap.session.high_water > 0 {
        snap.high_water = snap.session.high_water;
    }
    sort_messages(&mut snap.messages);
    Ok(snap)
}

pub fn sort_messages(messages: &mut [Message]) {
    messages.sort_by_key(|msg| {
        if msg.seq > 0 {
            (0_u8, msg.seq)
        } else {
            (1_u8, 0_i64)
        }
    });
}

pub fn replace_transcript(messages: &mut Vec<Message>, snapshot: Vec<Message>) {
    *messages = snapshot;
    sort_messages(messages);
}

pub fn event_inside_snapshot(cursor: i64, high_water: i64) -> bool {
    cursor > 0 && cursor <= high_water
}

pub fn covered_by_high_water(frame: &WsFrame, high_water: i64) -> bool {
    frame
        .cursor()
        .is_some_and(|cursor| event_inside_snapshot(cursor, high_water))
}

pub fn message_summary(content: &str) -> String {
    let line = content
        .lines()
        .rev()
        .find(|line| !line.trim().is_empty())
        .unwrap_or("");
    let flat = line.split_whitespace().collect::<Vec<_>>().join(" ");
    let mut chars = flat.chars();
    let summary: String = chars.by_ref().take(72).collect();
    if chars.next().is_some() {
        format!("{summary}…")
    } else if summary.is_empty() {
        "No messages yet".to_owned()
    } else {
        summary
    }
}

pub fn transcript_summary(messages: &[Message]) -> String {
    messages
        .iter()
        .rev()
        .filter(|msg| msg.role == "user" || msg.role == "assistant")
        .find_map(|msg| {
            let text = msg.display_text();
            (!text.trim().is_empty()).then(|| message_summary(&text))
        })
        .unwrap_or_else(|| "No messages yet".to_owned())
}

pub fn slugify_identifier(raw: &str, fallback: &str) -> String {
    let mut slug = String::new();
    let mut last_dash = false;
    for ch in raw.trim().chars() {
        if ch.is_ascii_alphanumeric() {
            slug.push(ch.to_ascii_lowercase());
            last_dash = false;
        } else if !slug.is_empty() && !last_dash {
            slug.push('-');
            last_dash = true;
        }
    }
    let trimmed = slug.trim_matches('-');
    if trimmed.is_empty() {
        fallback.to_owned()
    } else {
        trimmed.to_owned()
    }
}

fn required_str(value: &Value, keys: &[&str]) -> Result<String, String> {
    keys.iter()
        .find_map(|key| value.get(*key).and_then(Value::as_str))
        .filter(|s| !s.is_empty())
        .map(str::to_owned)
        .ok_or_else(|| format!("missing {}", keys.join(" or ")))
}

fn optional_str(value: &Value, keys: &[&str]) -> String {
    keys.iter()
        .find_map(|key| value.get(*key).and_then(Value::as_str))
        .unwrap_or("")
        .to_owned()
}

fn percent_encode(value: &str) -> String {
    let mut out = String::new();
    for byte in value.bytes() {
        match byte {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => {
                out.push(byte as char);
            }
            _ => out.push_str(&format!("%{byte:02X}")),
        }
    }
    out
}

fn rfc3339_nanos(value: &str) -> Option<i128> {
    let bytes = value.trim().as_bytes();
    if bytes.len() < 20
        || bytes[4] != b'-'
        || bytes[7] != b'-'
        || bytes[10] != b'T'
        || bytes[13] != b':'
        || bytes[16] != b':'
    {
        return None;
    }
    let year: i32 = std::str::from_utf8(&bytes[0..4]).ok()?.parse().ok()?;
    let month: u32 = std::str::from_utf8(&bytes[5..7]).ok()?.parse().ok()?;
    let day: u32 = std::str::from_utf8(&bytes[8..10]).ok()?.parse().ok()?;
    let hour: u32 = std::str::from_utf8(&bytes[11..13]).ok()?.parse().ok()?;
    let minute: u32 = std::str::from_utf8(&bytes[14..16]).ok()?.parse().ok()?;
    let second: u32 = std::str::from_utf8(&bytes[17..19]).ok()?.parse().ok()?;
    if !(1..=12).contains(&month)
        || !(1..=31).contains(&day)
        || hour > 23
        || minute > 59
        || second > 60
    {
        return None;
    }
    let mut idx = 19;
    let mut nanos: u32 = 0;
    if bytes.get(idx) == Some(&b'.') {
        idx += 1;
        let start = idx;
        while idx < bytes.len() && bytes[idx].is_ascii_digit() {
            idx += 1;
        }
        let digits = &bytes[start..idx];
        if digits.is_empty() || digits.len() > 9 {
            return None;
        }
        let mut scale = 100_000_000_u32;
        for digit in digits {
            nanos += u32::from(digit - b'0') * scale;
            scale /= 10;
        }
    }
    let offset = parse_utc_offset(&bytes[idx..])?;
    let days = days_from_civil(year, month, day)?;
    let secs = days * 86_400 + i64::from(hour) * 3_600 + i64::from(minute) * 60 + i64::from(second);
    let utc = secs.checked_sub(i64::from(offset))?;
    Some(i128::from(utc) * 1_000_000_000 + i128::from(nanos))
}

fn parse_utc_offset(bytes: &[u8]) -> Option<i32> {
    if bytes == b"Z" || bytes == b"z" {
        return Some(0);
    }
    if bytes.len() != 6 || (bytes[0] != b'+' && bytes[0] != b'-') || bytes[3] != b':' {
        return None;
    }
    let sign = if bytes[0] == b'-' { -1 } else { 1 };
    let hour: i32 = std::str::from_utf8(&bytes[1..3]).ok()?.parse().ok()?;
    let minute: i32 = std::str::from_utf8(&bytes[4..6]).ok()?.parse().ok()?;
    if hour > 23 || minute > 59 {
        return None;
    }
    Some(sign * (hour * 3_600 + minute * 60))
}

fn days_from_civil(mut year: i32, month: u32, day: u32) -> Option<i64> {
    if !(1..=12).contains(&month) || !(1..=31).contains(&day) {
        return None;
    }
    year -= i32::from(month <= 2);
    let era = if year >= 0 { year } else { year - 399 } / 400;
    let year_of_era = (year - era * 400) as u32;
    let day_of_year = (153 * (if month > 2 { month - 3 } else { month + 9 }) + 2) / 5 + day - 1;
    let day_of_era = year_of_era * 365 + year_of_era / 4 - year_of_era / 100 + day_of_year;
    Some(i64::from(era) * 146_097 + i64::from(day_of_era) - 719_468)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn health_and_connection_badges_classify_cloud_local_and_disconnected() {
        let ok: Health = serde_json::from_str(r#"{"status":"ok","driver":"sqlite"}"#).unwrap();
        assert!(ok.is_ok());
        assert_eq!(ok.driver, "sqlite");

        let down: Health =
            serde_json::from_str(r#"{"status":"unavailable","driver":"postgres"}"#).unwrap();
        assert!(!down.is_ok());

        assert_eq!(server_connection_badge("https://api.philo.sh", true), "Cloud");
        assert_eq!(
            server_connection_badge("http://127.0.0.1:8080", true),
            "Local server"
        );
        assert_eq!(
            server_connection_badge("https://192.168.1.42:8443", true),
            "Local server"
        );
        assert_eq!(
            server_connection_badge("https://localhost:8443", true),
            "Local server"
        );
        assert_eq!(
            server_connection_badge("https://api.philo.sh", false),
            "Disconnected"
        );
    }

    #[test]
    fn agent_shape_is_deterministic_in_zero_to_three() {
        let a = Agent {
            id: "agent-alpha".to_owned(),
            name: "Alpha".to_owned(),
            ..Agent::default()
        };
        let b = Agent {
            id: "agent-alpha".to_owned(),
            name: "Renamed".to_owned(),
            ..Agent::default()
        };
        assert_eq!(a.shape(), b.shape());
        assert!(a.shape() < 4);
    }

    #[test]
    fn model_endpoint_hands_and_role_binding_contracts_parse() {
        let ep: ModelEndpoint = serde_json::from_str(
            r#"{
                "id":"ep-1",
                "ownerId":"owner-1",
                "label":"Primary Endpoint",
                "dialect":"openai-responses",
                "baseUrl":"https://api.openai.com/v1",
                "apiKeySecretId":"sec-1",
                "sessionHeaderName":"X-Session-Id",
                "allowPlainHttp":false
            }"#,
        )
        .unwrap();
        assert_eq!(ep.dialect, DIALECT_OPENAI_RESPONSES);
        assert_eq!(ep.session_header_name, "X-Session-Id");

        let hands: HandsCatalog = serde_json::from_str(
            r#"{"sandboxDrivers":["none","local-restricted"],"codingDrivers":["disabled"]}"#,
        )
        .unwrap();
        assert_eq!(hands.sandbox_drivers, vec!["none", "local-restricted"]);
        assert_eq!(hands.coding_drivers, vec!["disabled"]);

        let binding: RoleBinding = serde_json::from_str(
            r#"{"role":"brain.primary","endpointId":"ep-1","modelId":"gpt-5"}"#,
        )
        .unwrap();
        assert_eq!(binding.role, ROLE_BRAIN_PRIMARY);
        assert_eq!(binding.model_id, "gpt-5");
    }

    #[test]
    fn multipart_message_renders_text_errors_and_paired_activities() {
        let asst: Message = serde_json::from_str(
            r#"{
                "id":"m-2",
                "sessionId":"s-1",
                "seq":2,
                "role":"assistant",
                "status":"complete",
                "parts":[
                    {"kind":"thinking","thinking":{"summary":"Check memory first"}},
                    {"kind":"text","text":"Looking up preferences."},
                    {"kind":"tool_call","toolCall":{"callId":"c-1","name":"memory_search","argumentsJson":"{\"query\":\"tea\"}"}}
                ]
            }"#,
        )
        .unwrap();
        let tool_msg: Message = serde_json::from_str(
            r#"{
                "id":"m-3",
                "sessionId":"s-1",
                "seq":3,
                "role":"tool",
                "status":"complete",
                "parts":[
                    {"kind":"tool_result","toolResult":{"callId":"c-1","name":"memory_search","output":"{\"results\":[]}","isError":false,"byteSize":14}}
                ]
            }"#,
        )
        .unwrap();
        assert_eq!(asst.display_text(), "Looking up preferences.");
        assert!(asst.is_visible_in_thread());
        assert!(!tool_msg.is_visible_in_thread());

        let activities = session_activities(&[asst, tool_msg]);
        assert_eq!(activities.len(), 2);
        assert_eq!(activities[0].kind, "thinking");
        assert_eq!(activities[0].detail, "Check memory first");
        assert_eq!(activities[1].kind, "tool");
        assert_eq!(activities[1].title, "memory_search");
        assert_eq!(activities[1].status, "completed");
        assert!(activities[1].detail.contains("Args:"));
        assert!(activities[1].detail.contains("Result:"));
    }

    #[test]
    fn ws_frames_and_business_envelopes_parse_all_pr5_events() {
        let sub = WsFrame::parse(r#"{"type":"subscribed","sessionId":"s-1"}"#).unwrap();
        assert_eq!(
            sub,
            WsFrame::Subscribed {
                session_id: "s-1".to_owned()
            }
        );
        assert_eq!(sub.cursor(), None);

        let delta = WsFrame::parse(
            r#"{"type":"message.delta","sessionId":"s-1","messageId":"m-1","textDelta":"Hi","thinkingDelta":"plan"}"#,
        )
        .unwrap();
        assert_eq!(delta.cursor(), None);
        assert_eq!(delta.session_id(), Some("s-1"));

        let completed = WsFrame::parse(
            r#"{"type":"message.completed","cursor":9,"sessionId":"s-1","message":{"id":"m-1","sessionId":"s-1","seq":2,"role":"assistant","status":"complete","parts":[{"kind":"text","text":"Hello"}]}}"#,
        )
        .unwrap();
        assert_eq!(completed.cursor(), Some(9));
        assert!(covered_by_high_water(&completed, 9));
        assert!(!covered_by_high_water(&completed, 8));

        let env: BusinessEventEnvelope = serde_json::from_str(
            r#"{"cursor":11,"sessionId":"s-1","eventType":"approval.requested","payloadJson":{"id":"ap-1","sessionId":"s-1","messageId":"m-1","toolName":"host_action","actionSummary":"Run echo","status":"pending","updatedAt":"2026-12-08T10:00:00Z"}}"#,
        )
        .unwrap();
        let frame = env.into_frame().unwrap();
        assert_eq!(frame.cursor(), Some(11));
        match frame {
            WsFrame::Approval { approval, .. } => {
                assert!(approval.can_decide());
                assert_eq!(approval.tool_name, "host_action");
            }
            other => panic!("unexpected frame {other:?}"),
        }

        let task_frame = WsFrame::parse(
            r#"{"type":"hand_task.updated","cursor":12,"sessionId":"s-1","handTask":{"id":"ht-1","sessionId":"s-1","slot":"coding","driver":"local","status":"running","summary":"Refactor"}}"#,
        )
        .unwrap();
        assert_eq!(task_frame.cursor(), Some(12));
    }

    #[test]
    fn unsequenced_streaming_messages_sort_at_newest_end() {
        let mut msgs = vec![
            Message {
                id: "stream".to_owned(),
                seq: 0,
                role: "assistant".to_owned(),
                status: "streaming".to_owned(),
                ..Message::default()
            },
            Message {
                id: "m2".to_owned(),
                seq: 2,
                role: "assistant".to_owned(),
                ..Message::default()
            },
            Message {
                id: "m1".to_owned(),
                seq: 1,
                role: "user".to_owned(),
                ..Message::default()
            },
        ];
        sort_messages(&mut msgs);
        assert_eq!(msgs[0].id, "m1");
        assert_eq!(msgs[1].id, "m2");
        assert_eq!(msgs[2].id, "stream");
    }
}
