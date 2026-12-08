package policy

import (
	"strings"

	"github.com/yosuang/philo/server/internal/domain"
)

type ToolClass string

const (
	ClassSafeRead         ToolClass = "safe_read"
	ClassWorkspaceWrite   ToolClass = "workspace_write"
	ClassExternalIngest   ToolClass = "external_ingest"
	ClassHostMutate       ToolClass = "host_mutate"
	ClassNetworkEgress    ToolClass = "network_egress"
	ClassCredentialAccess ToolClass = "credential_access"
	ClassCodingDelegation ToolClass = "coding_delegation"
)

func (c ToolClass) IsValid() bool {
	switch c {
	case ClassSafeRead,
		ClassWorkspaceWrite,
		ClassExternalIngest,
		ClassHostMutate,
		ClassNetworkEgress,
		ClassCredentialAccess,
		ClassCodingDelegation:
		return true
	default:
		return false
	}
}

type toolRule struct {
	class       ToolClass
	sourceTaint domain.TaintFlag
}

var defaultToolTable = map[string]toolRule{
	"read_file":                {class: ClassSafeRead},
	"list_dir":                 {class: ClassSafeRead},
	"list_files":               {class: ClassSafeRead},
	"glob":                     {class: ClassSafeRead},
	"grep":                     {class: ClassSafeRead},
	"search_workspace":         {class: ClassSafeRead},
	"memory_search":            {class: ClassSafeRead},
	"session_status":           {class: ClassSafeRead},
	"coding_task_status":       {class: ClassSafeRead},
	"get_coding_task":          {class: ClassSafeRead},
	"write_file":               {class: ClassWorkspaceWrite},
	"edit_file":                {class: ClassWorkspaceWrite},
	"patch_file":               {class: ClassWorkspaceWrite},
	"delete_file":              {class: ClassWorkspaceWrite},
	"mkdir":                    {class: ClassWorkspaceWrite},
	"web_fetch":                {class: ClassExternalIngest, sourceTaint: domain.TaintExternalWeb},
	"web_search":               {class: ClassExternalIngest, sourceTaint: domain.TaintExternalWeb},
	"fetch_url":                {class: ClassExternalIngest, sourceTaint: domain.TaintExternalWeb},
	"read_external_file":       {class: ClassExternalIngest, sourceTaint: domain.TaintExternalFile},
	"ingest_external_file":     {class: ClassExternalIngest, sourceTaint: domain.TaintExternalFile},
	"ingest_message":           {class: ClassExternalIngest, sourceTaint: domain.TaintThirdPartyMessage},
	"read_third_party_message": {class: ClassExternalIngest, sourceTaint: domain.TaintThirdPartyMessage},
	"exec":                     {class: ClassHostMutate},
	"sandbox_exec":             {class: ClassHostMutate},
	"shell":                    {class: ClassHostMutate},
	"host_exec":                {class: ClassHostMutate},
	"run_command":              {class: ClassHostMutate},
	"http_request":             {class: ClassNetworkEgress},
	"webhook_post":             {class: ClassNetworkEgress},
	"network_request":          {class: ClassNetworkEgress},
	"post_url":                 {class: ClassNetworkEgress},
	"read_secret":              {class: ClassCredentialAccess},
	"use_credential":           {class: ClassCredentialAccess},
	"vault_get":                {class: ClassCredentialAccess},
	"get_secret":               {class: ClassCredentialAccess},
	"coding_task_submit":       {class: ClassCodingDelegation},
	"submit_coding_task":       {class: ClassCodingDelegation},
	"delegate_coding":          {class: ClassCodingDelegation},
	"coding_hand":              {class: ClassCodingDelegation},
}

type Classifier struct {
	rules        map[string]toolRule
	defaultClass ToolClass
}

var stdClassifier = NewClassifier(nil)

func DefaultClassifier() *Classifier {
	return stdClassifier
}

func NewClassifier(overrides map[string]ToolClass) *Classifier {
	rules := make(map[string]toolRule, len(defaultToolTable)+len(overrides))
	for name, rule := range defaultToolTable {
		rules[name] = rule
	}
	for name, class := range overrides {
		key := normalizeToolName(name)
		if key == "" {
			continue
		}
		if !class.IsValid() {
			class = ClassHostMutate
		}
		existing := rules[key]
		existing.class = class
		if class == ClassExternalIngest && existing.sourceTaint == "" {
			existing.sourceTaint = domain.TaintExternalWeb
		}
		rules[key] = existing
	}
	return &Classifier{
		rules:        rules,
		defaultClass: ClassHostMutate,
	}
}

func (c *Classifier) Classify(toolName string) ToolClass {
	if c == nil {
		return stdClassifier.Classify(toolName)
	}
	key := normalizeToolName(toolName)
	if key == "" {
		return c.failClosedClass()
	}
	rule, ok := c.rules[key]
	if !ok || !rule.class.IsValid() {
		return c.failClosedClass()
	}
	return rule.class
}

func (c *Classifier) SourceTaint(toolName string, explicit domain.TaintFlag) domain.TaintFlag {
	if trimmed := domain.TaintFlag(strings.TrimSpace(string(explicit))); trimmed != "" {
		return trimmed
	}
	if c == nil {
		return stdClassifier.SourceTaint(toolName, explicit)
	}
	if rule, ok := c.rules[normalizeToolName(toolName)]; ok && rule.sourceTaint != "" {
		return rule.sourceTaint
	}
	return domain.TaintExternalWeb
}

func (c *Classifier) failClosedClass() ToolClass {
	if c != nil && c.defaultClass.IsValid() {
		return c.defaultClass
	}
	return ClassHostMutate
}

func PropagateTaints(current domain.TaintSet, class ToolClass, source domain.TaintFlag) (domain.TaintSet, domain.TaintFlag) {
	if class != ClassExternalIngest {
		return current, ""
	}
	effective := domain.TaintFlag(strings.TrimSpace(string(source)))
	if effective == "" {
		effective = domain.TaintExternalWeb
	}
	return current.With(effective), effective
}

func normalizeToolName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}
