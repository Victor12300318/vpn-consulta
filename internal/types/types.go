package types

import "encoding/json"

type CommandType string

const (
	CmdEndCall              CommandType = "end_call"
	CmdTransferToNumber     CommandType = "transfer_to_number"
	CmdContextualUpdate     CommandType = "contextual_update"
	CmdEnableHumanTakeover  CommandType = "enable_human_takeover"
	CmdSendHumanMessage     CommandType = "send_human_message"
	CmdDisableHumanTakeover CommandType = "disable_human_takeover"
)

var AllowedCommands = []CommandType{
	CmdEndCall,
	CmdTransferToNumber,
	CmdContextualUpdate,
	CmdEnableHumanTakeover,
	CmdSendHumanMessage,
	CmdDisableHumanTakeover,
}

type ControlCommand struct {
	CommandType CommandType    `json:"command_type"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// Workspace is persisted internally on disk. APIKey is never returned to clients.
type Workspace struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	APIKey        string `json:"apiKey"`
	Color         string `json:"color"`
	Enabled       bool   `json:"enabled"`
	AccountEmail  string `json:"accountEmail,omitempty"`
	AccountName   string `json:"accountName,omitempty"`
	Tier          string `json:"tier,omitempty"`
	AgentCount    int    `json:"agentCount"`
	LastStatus    string `json:"lastStatus"`
	LastError     string `json:"lastError,omitempty"`
	LastCheckedAt int64  `json:"lastCheckedAt,omitempty"`
	CreatedAt     int64  `json:"createdAt"`
}

// PublicWorkspace is safe to return in REST responses.
type PublicWorkspace struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	MaskedKey     string `json:"maskedKey"`
	Color         string `json:"color"`
	Enabled       bool   `json:"enabled"`
	AccountEmail  string `json:"accountEmail,omitempty"`
	AccountName   string `json:"accountName,omitempty"`
	Tier          string `json:"tier,omitempty"`
	AgentCount    int    `json:"agentCount"`
	LastStatus    string `json:"lastStatus"`
	LastError     string `json:"lastError,omitempty"`
	LastCheckedAt int64  `json:"lastCheckedAt,omitempty"`
	CreatedAt     int64  `json:"createdAt"`
}

type WorkspaceError struct {
	WorkspaceID   string `json:"workspaceId"`
	WorkspaceName string `json:"workspaceName"`
	Error         string `json:"error"`
}

// ActiveConversation matches the trimmed frontend contract enriched with workspace metadata.
type ActiveConversation struct {
	ConversationID    string  `json:"conversationId"`
	WorkspaceID       string  `json:"workspaceId"`
	WorkspaceName     string  `json:"workspaceName"`
	WorkspaceColor    string  `json:"workspaceColor"`
	AgentID           string  `json:"agentId"`
	AgentName         *string `json:"agentName"`
	StartTimeUnixSecs int64   `json:"startTimeUnixSecs"`
	CallDurationSecs  int64   `json:"callDurationSecs"`
	MessageCount      int     `json:"messageCount"`
	Status            string  `json:"status"`
	CallSuccessful    string  `json:"callSuccessful,omitempty"`
	Direction         *string `json:"direction"`
	Source            *string `json:"source"`
	CallerNumber      string  `json:"callerNumber,omitempty"`
	AgentNumber       string  `json:"agentNumber,omitempty"`
	CallSID           string  `json:"callSid,omitempty"`
	Environment       string  `json:"environment,omitempty"`
	LastTurnRole      string  `json:"lastTurnRole,omitempty"`
	LastTurnText      string  `json:"lastTurnText,omitempty"`
}

type AgentSummary struct {
	AgentID              string `json:"agentId"`
	Name                 string `json:"name"`
	WorkspaceID          string `json:"workspaceId"`
	WorkspaceName        string `json:"workspaceName"`
	WorkspaceColor       string `json:"workspaceColor"`
	LastCallTimeUnixSecs *int64 `json:"lastCallTimeUnixSecs,omitempty"`
}

// ElevenLabs upstream REST structs
type ElevenLabsConversationSummary struct {
	ConversationID            string  `json:"conversation_id"`
	AgentID                   string  `json:"agent_id"`
	AgentName                 *string `json:"agent_name"`
	StartTimeUnixSecs         int64   `json:"start_time_unix_secs"`
	CallDurationSecs          int64   `json:"call_duration_secs"`
	MessageCount              int     `json:"message_count"`
	Status                    string  `json:"status"`
	CallSuccessful            string  `json:"call_successful"`
	Direction                 *string `json:"direction"`
	ConversationInitiationSrc *string `json:"conversation_initiation_source"`
}

type ListConversationsResponse struct {
	Conversations []ElevenLabsConversationSummary `json:"conversations"`
	HasMore       bool                            `json:"has_more"`
	NextCursor    *string                         `json:"next_cursor"`
}

type ElevenLabsAgent struct {
	AgentID              string `json:"agent_id"`
	Name                 string `json:"name"`
	LastCallTimeUnixSecs *int64 `json:"last_call_time_unix_secs"`
}

type ListAgentsResponse struct {
	Agents     []ElevenLabsAgent `json:"agents"`
	HasMore    bool              `json:"has_more"`
	NextCursor *string           `json:"next_cursor"`
}

// ProxyMessage is sent over /monitor/{conversationId}.
type ProxyMessage struct {
	Type        string          `json:"type"`
	Status      string          `json:"status,omitempty"`
	Detail      string          `json:"detail,omitempty"`
	Event       json.RawMessage `json:"event,omitempty"`
	CommandType string          `json:"command_type,omitempty"`
}

type SubscriptionTarget struct {
	ConversationID string `json:"conversationId"`
	WorkspaceID    string `json:"workspaceId,omitempty"`
}

// SupervisorClientMessage is sent from browser -> backend over /supervisor.
type SupervisorClientMessage struct {
	Type            string               `json:"type"`
	Subscriptions   []SubscriptionTarget `json:"subscriptions,omitempty"`
	ConversationIDs []string             `json:"conversationIds,omitempty"`
	ConversationID  string               `json:"conversationId,omitempty"`
	WorkspaceID     string               `json:"workspaceId,omitempty"`
	Command         json.RawMessage      `json:"command,omitempty"`
}

// SupervisorServerMessage is sent from backend -> browser over /supervisor.
type SupervisorServerMessage struct {
	Type           string          `json:"type"`
	Status         string          `json:"status,omitempty"`
	Detail         string          `json:"detail,omitempty"`
	ConversationID string          `json:"conversationId,omitempty"`
	WorkspaceID    string          `json:"workspaceId,omitempty"`
	Event          json.RawMessage `json:"event,omitempty"`
	CommandType    string          `json:"command_type,omitempty"`
}
