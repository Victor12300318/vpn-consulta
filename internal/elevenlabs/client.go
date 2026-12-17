package elevenlabs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"consultar-cpf/internal/types"
	"consultar-cpf/internal/workspaces"
)

type Client struct {
	baseURL string
	http    *http.Client
}

func NewClient(baseURL string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: 12 * time.Second},
	}
}

func (c *Client) doJSON(ctx context.Context, apiKey, path string, query url.Values, out any) (int, string, error) {
	u, err := url.Parse(c.baseURL + path)
	if err != nil {
		return 0, "", err
	}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("xi-api-key", apiKey)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, "", err
	}
	bodyStr := strings.TrimSpace(string(bodyBytes))

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, bodyStr, fmt.Errorf("ElevenLabs API %d %s: %s", resp.StatusCode, http.StatusText(resp.StatusCode), truncate(bodyStr, 220))
	}
	if out != nil && len(bodyBytes) > 0 {
		if err := json.Unmarshal(bodyBytes, out); err != nil {
			return resp.StatusCode, bodyStr, fmt.Errorf("decode response: %w", err)
		}
	}
	return resp.StatusCode, bodyStr, nil
}

func (c *Client) ValidateKey(ctx context.Context, apiKey string) workspaces.CheckResult {
	// 1. Validate ElevenAgents conversations endpoint first (works with scoped ElevenAgents-only keys).
	cq := url.Values{}
	cq.Set("page_size", "1")
	convCode, convBody, convErr := c.doJSON(ctx, apiKey, "/v1/convai/conversations", cq, nil)
	if convCode == http.StatusUnauthorized || convCode == http.StatusForbidden {
		return workspaces.CheckResult{
			Status: "auth_error",
			Error:  fmt.Sprintf("Chave sem permissão em ElevenAgents (%d): %s", convCode, truncate(convBody, 180)),
		}
	}
	if convErr != nil {
		return workspaces.CheckResult{
			Status: "error",
			Error:  convErr.Error(),
		}
	}

	// 2. Fetch agents count (required for agent listing, allowed by ElevenAgents scope).
	q := url.Values{}
	q.Set("page_size", "50")
	var agentsResp types.ListAgentsResponse
	agCode, agBody, agErr := c.doJSON(ctx, apiKey, "/v1/convai/agents", q, &agentsResp)
	if agCode == http.StatusUnauthorized || agCode == http.StatusForbidden {
		return workspaces.CheckResult{
			Status: "auth_error",
			Error:  fmt.Sprintf("Sem acesso aos agentes ElevenLabs (%d): %s", agCode, truncate(agBody, 180)),
		}
	}
	if agErr != nil {
		return workspaces.CheckResult{
			Status: "error",
			Error:  agErr.Error(),
		}
	}

	// 3. /v1/user is strictly optional metadata; scoped ElevenAgents keys often lack user_read.
	var userResp struct {
		FirstName    string `json:"first_name"`
		LastName     string `json:"last_name"`
		Email        string `json:"email"`
		Subscription struct {
			Tier string `json:"tier"`
		} `json:"subscription"`
	}
	userCode, _, userErr := c.doJSON(ctx, apiKey, "/v1/user", nil, &userResp)
	var accountEmail, accountName, tier string
	if userErr == nil && userCode >= 200 && userCode < 300 {
		accountEmail = userResp.Email
		accountName = strings.TrimSpace(userResp.FirstName + " " + userResp.LastName)
		tier = userResp.Subscription.Tier
	}

	return workspaces.CheckResult{
		AccountEmail: accountEmail,
		AccountName:  accountName,
		Tier:         tier,
		AgentCount:   len(agentsResp.Agents),
		Status:       "connected",
	}
}

func (c *Client) ListActiveForWorkspace(ctx context.Context, ws types.Workspace, agentID string) ([]types.ActiveConversation, error) {
	q := url.Values{}
	q.Set("page_size", "100")
	for _, st := range []string{"done", "processing", "failed", "initiated"} {
		q.Add("exclude_statuses", st)
	}
	if agentID != "" {
		q.Set("agent_id", agentID)
	}

	var data types.ListConversationsResponse
	if _, _, err := c.doJSON(ctx, ws.APIKey, "/v1/convai/conversations", q, &data); err != nil {
		return nil, err
	}

	out := make([]types.ActiveConversation, 0, len(data.Conversations))
	for _, conv := range data.Conversations {
		if conv.Status != "in-progress" {
			continue
		}
		out = append(out, toActive(ws, conv))
	}

	// Enrich recent active conversations (< 2 hours old, capped at 12) concurrently with SIP/caller/transcript preview.
	now := time.Now().Unix()
	var wg sync.WaitGroup
	enriched := 0
	for i := range out {
		if now-out[i].StartTimeUnixSecs > 7200 || enriched >= 12 {
			continue
		}
		enriched++
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			dctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
			defer cancel()
			c.enrichActiveConversation(dctx, ws, &out[idx])
		}()
	}
	wg.Wait()

	return out, nil
}

func (c *Client) enrichActiveConversation(ctx context.Context, ws types.Workspace, conv *types.ActiveConversation) {
	raw, err := c.GetConversationDetail(ctx, ws, conv.ConversationID)
	if err != nil {
		return
	}
	var det struct {
		Environment string `json:"environment"`
		Metadata    struct {
			PhoneCall *struct {
				ExternalNumber string `json:"external_number"`
				AgentNumber    string `json:"agent_number"`
				CallSID        string `json:"call_sid"`
			} `json:"phone_call"`
		} `json:"metadata"`
		Transcript []struct {
			Role    string `json:"role"`
			Message string `json:"message"`
		} `json:"transcript"`
	}
	if err := json.Unmarshal(raw, &det); err != nil {
		return
	}
	conv.Environment = det.Environment
	if det.Metadata.PhoneCall != nil {
		conv.CallerNumber = det.Metadata.PhoneCall.ExternalNumber
		conv.AgentNumber = det.Metadata.PhoneCall.AgentNumber
		conv.CallSID = det.Metadata.PhoneCall.CallSID
	}
	if n := len(det.Transcript); n > 0 {
		conv.LastTurnRole = det.Transcript[n-1].Role
		conv.LastTurnText = truncate(det.Transcript[n-1].Message, 180)
		if conv.MessageCount == 0 {
			conv.MessageCount = n
		}
	}
}

func (c *Client) ListHistoryForWorkspace(ctx context.Context, ws types.Workspace, agentID string) ([]types.ActiveConversation, error) {
	q := url.Values{}
	q.Set("page_size", "30")
	if agentID != "" {
		q.Set("agent_id", agentID)
	}

	var data types.ListConversationsResponse
	if _, _, err := c.doJSON(ctx, ws.APIKey, "/v1/convai/conversations", q, &data); err != nil {
		return nil, err
	}

	out := make([]types.ActiveConversation, 0, len(data.Conversations))
	for _, conv := range data.Conversations {
		if conv.Status == "in-progress" {
			continue
		}
		out = append(out, toActive(ws, conv))
	}
	return out, nil
}

func (c *Client) ListAgentsForWorkspace(ctx context.Context, ws types.Workspace) ([]types.AgentSummary, error) {
	q := url.Values{}
	q.Set("page_size", "100")
	var data types.ListAgentsResponse
	if _, _, err := c.doJSON(ctx, ws.APIKey, "/v1/convai/agents", q, &data); err != nil {
		return nil, err
	}
	out := make([]types.AgentSummary, 0, len(data.Agents))
	for _, ag := range data.Agents {
		out = append(out, types.AgentSummary{
			AgentID:              ag.AgentID,
			Name:                 ag.Name,
			WorkspaceID:          ws.ID,
			WorkspaceName:        ws.Name,
			WorkspaceColor:       ws.Color,
			LastCallTimeUnixSecs: ag.LastCallTimeUnixSecs,
		})
	}
	return out, nil
}

func (c *Client) GetConversationDetail(ctx context.Context, ws types.Workspace, conversationID string) (json.RawMessage, error) {
	_, body, err := c.doJSON(ctx, ws.APIKey, "/v1/convai/conversations/"+url.PathEscape(conversationID), nil, nil)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(body), nil
}

func (c *Client) AggregateActiveConversations(ctx context.Context, wss []types.Workspace, agentID string) ([]types.ActiveConversation, []types.WorkspaceError) {
	return aggregateConvs(ctx, wss, func(w types.Workspace) ([]types.ActiveConversation, error) {
		return c.ListActiveForWorkspace(ctx, w, agentID)
	})
}

func (c *Client) AggregateHistoryConversations(ctx context.Context, wss []types.Workspace, agentID string) ([]types.ActiveConversation, []types.WorkspaceError) {
	return aggregateConvs(ctx, wss, func(w types.Workspace) ([]types.ActiveConversation, error) {
		return c.ListHistoryForWorkspace(ctx, w, agentID)
	})
}

func (c *Client) AggregateAgents(ctx context.Context, wss []types.Workspace) ([]types.AgentSummary, []types.WorkspaceError) {
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		agents = make([]types.AgentSummary, 0)
		errs   = make([]types.WorkspaceError, 0)
	)

	for _, w := range wss {
		ws := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			list, err := c.ListAgentsForWorkspace(ctx, ws)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, types.WorkspaceError{
					WorkspaceID:   ws.ID,
					WorkspaceName: ws.Name,
					Error:         err.Error(),
				})
				return
			}
			agents = append(agents, list...)
		}()
	}
	wg.Wait()

	sort.Slice(agents, func(i, j int) bool {
		if agents[i].WorkspaceName == agents[j].WorkspaceName {
			return agents[i].Name < agents[j].Name
		}
		return agents[i].WorkspaceName < agents[j].WorkspaceName
	})
	return agents, errs
}

func aggregateConvs(
	ctx context.Context,
	wss []types.Workspace,
	fetchFn func(types.Workspace) ([]types.ActiveConversation, error),
) ([]types.ActiveConversation, []types.WorkspaceError) {
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		convs = make([]types.ActiveConversation, 0)
		errs  = make([]types.WorkspaceError, 0)
	)

	for _, w := range wss {
		ws := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, err := fetchFn(ws)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, types.WorkspaceError{
					WorkspaceID:   ws.ID,
					WorkspaceName: ws.Name,
					Error:         err.Error(),
				})
				return
			}
			convs = append(convs, items...)
		}()
	}
	wg.Wait()

	sort.Slice(convs, func(i, j int) bool {
		return convs[i].StartTimeUnixSecs > convs[j].StartTimeUnixSecs
	})
	return convs, errs
}

func toActive(ws types.Workspace, c types.ElevenLabsConversationSummary) types.ActiveConversation {
	return types.ActiveConversation{
		ConversationID:    c.ConversationID,
		WorkspaceID:       ws.ID,
		WorkspaceName:     ws.Name,
		WorkspaceColor:    ws.Color,
		AgentID:           c.AgentID,
		AgentName:         c.AgentName,
		StartTimeUnixSecs: c.StartTimeUnixSecs,
		CallDurationSecs:  c.CallDurationSecs,
		MessageCount:      c.MessageCount,
		Status:            c.Status,
		CallSuccessful:    c.CallSuccessful,
		Direction:         c.Direction,
		Source:            c.ConversationInitiationSrc,
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
