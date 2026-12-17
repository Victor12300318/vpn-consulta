package workspaces

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"consultar-cpf/internal/types"
)

var (
	ErrNotFound     = errors.New("workspace not found")
	ErrDuplicateKey = errors.New("a workspace with this API key is already connected")
	ErrInvalidInput = errors.New("invalid workspace input")
)

var defaultPalette = []string{"#142B4A", "#F58220", "#0EA5E9", "#059669", "#7C3AED", "#DB2777"}

type CreateInput struct {
	Name         string
	APIKey       string
	Color        string
	AccountEmail string
	AccountName  string
	Tier         string
	AgentCount   int
	LastStatus   string
	LastError    string
}

type UpdateInput struct {
	Name    *string `json:"name"`
	Color   *string `json:"color"`
	Enabled *bool   `json:"enabled"`
	APIKey  *string `json:"apiKey"`
}

type CheckResult struct {
	AccountEmail string `json:"accountEmail,omitempty"`
	AccountName  string `json:"accountName,omitempty"`
	Tier         string `json:"tier,omitempty"`
	AgentCount   int    `json:"agentCount"`
	Status       string `json:"status"`
	Error        string `json:"error,omitempty"`
}

type Store struct {
	mu         sync.RWMutex
	filePath   string
	workspaces []types.Workspace
}

func NewStore(filePath string) (*Store, error) {
	s := &Store{filePath: filePath}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.filePath)
	if errors.Is(err, os.ErrNotExist) {
		s.workspaces = nil
		return nil
	}
	if err != nil {
		return err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		s.workspaces = nil
		return nil
	}
	var list []types.Workspace
	if err := json.Unmarshal(data, &list); err != nil {
		return fmt.Errorf("parse workspaces file: %w", err)
	}
	s.workspaces = list
	return nil
}

func (s *Store) saveLocked() error {
	if s.filePath == "" {
		return nil
	}
	dir := filepath.Dir(s.filePath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	payload, err := json.MarshalIndent(s.workspaces, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := s.filePath + ".tmp"
	if err := os.WriteFile(tmpPath, payload, 0o600); err != nil {
		return err
	}
	return os.Rename(tmpPath, s.filePath)
}

func MaskKey(key string) string {
	k := strings.TrimSpace(key)
	if len(k) <= 8 {
		return "••••"
	}
	prefix := k[:4]
	if strings.HasPrefix(k, "sk_") && len(k) > 10 {
		prefix = k[:6]
	}
	return prefix + "••••" + k[len(k)-4:]
}

func toPublic(w types.Workspace) types.PublicWorkspace {
	return types.PublicWorkspace{
		ID:            w.ID,
		Name:          w.Name,
		MaskedKey:     MaskKey(w.APIKey),
		Color:         w.Color,
		Enabled:       w.Enabled,
		AccountEmail:  w.AccountEmail,
		AccountName:   w.AccountName,
		Tier:          w.Tier,
		AgentCount:    w.AgentCount,
		LastStatus:    w.LastStatus,
		LastError:     w.LastError,
		LastCheckedAt: w.LastCheckedAt,
		CreatedAt:     w.CreatedAt,
	}
}

func randomID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "ws_" + hex.EncodeToString(b)
}

func (s *Store) EnsureEnvSeed(apiKey string) {
	k := strings.TrimSpace(apiKey)
	if k == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range s.workspaces {
		if w.APIKey == k {
			return
		}
	}
	now := time.Now().Unix()
	s.workspaces = append(s.workspaces, types.Workspace{
		ID:            randomID(),
		Name:          "Workspace Principal (.env)",
		APIKey:        k,
		Color:         defaultPalette[0],
		Enabled:       true,
		LastStatus:    "untested",
		CreatedAt:     now,
		LastCheckedAt: 0,
	})
	_ = s.saveLocked()
}

func (s *Store) ListPublic() []types.PublicWorkspace {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]types.PublicWorkspace, 0, len(s.workspaces))
	for _, w := range s.workspaces {
		out = append(out, toPublic(w))
	}
	return out
}

func (s *Store) ListEnabled() []types.Workspace {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]types.Workspace, 0, len(s.workspaces))
	for _, w := range s.workspaces {
		if w.Enabled {
			out = append(out, w)
		}
	}
	return out
}

func (s *Store) Count() (total int, enabled int) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, w := range s.workspaces {
		total++
		if w.Enabled {
			enabled++
		}
	}
	return total, enabled
}

func (s *Store) GetByID(id string) (types.Workspace, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, w := range s.workspaces {
		if w.ID == id {
			return w, true
		}
	}
	return types.Workspace{}, false
}

func (s *Store) Create(in CreateInput) (types.PublicWorkspace, error) {
	apiKey := strings.TrimSpace(in.APIKey)
	if apiKey == "" {
		return types.PublicWorkspace{}, fmt.Errorf("%w: apiKey is required", ErrInvalidInput)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	for _, existing := range s.workspaces {
		if existing.APIKey == apiKey {
			return types.PublicWorkspace{}, ErrDuplicateKey
		}
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		if strings.TrimSpace(in.AccountName) != "" {
			name = strings.TrimSpace(in.AccountName)
		} else {
			name = fmt.Sprintf("Workspace %d", len(s.workspaces)+1)
		}
	}
	color := strings.TrimSpace(in.Color)
	if color == "" {
		color = defaultPalette[len(s.workspaces)%len(defaultPalette)]
	}
	status := in.LastStatus
	if status == "" {
		status = "untested"
	}

	now := time.Now().Unix()
	ws := types.Workspace{
		ID:            randomID(),
		Name:          name,
		APIKey:        apiKey,
		Color:         color,
		Enabled:       true,
		AccountEmail:  in.AccountEmail,
		AccountName:   in.AccountName,
		Tier:          in.Tier,
		AgentCount:    in.AgentCount,
		LastStatus:    status,
		LastError:     in.LastError,
		LastCheckedAt: now,
		CreatedAt:     now,
	}

	s.workspaces = append(s.workspaces, ws)
	if err := s.saveLocked(); err != nil {
		return types.PublicWorkspace{}, err
	}
	return toPublic(ws), nil
}

func (s *Store) Update(id string, in UpdateInput) (types.PublicWorkspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.workspaces {
		if s.workspaces[i].ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		return types.PublicWorkspace{}, ErrNotFound
	}

	if in.APIKey != nil {
		newKey := strings.TrimSpace(*in.APIKey)
		if newKey == "" {
			return types.PublicWorkspace{}, fmt.Errorf("%w: apiKey cannot be empty", ErrInvalidInput)
		}
		for i, existing := range s.workspaces {
			if i != idx && existing.APIKey == newKey {
				return types.PublicWorkspace{}, ErrDuplicateKey
			}
		}
		s.workspaces[idx].APIKey = newKey
		s.workspaces[idx].LastStatus = "untested"
	}
	if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
		s.workspaces[idx].Name = strings.TrimSpace(*in.Name)
	}
	if in.Color != nil && strings.TrimSpace(*in.Color) != "" {
		s.workspaces[idx].Color = strings.TrimSpace(*in.Color)
	}
	if in.Enabled != nil {
		s.workspaces[idx].Enabled = *in.Enabled
	}

	if err := s.saveLocked(); err != nil {
		return types.PublicWorkspace{}, err
	}
	return toPublic(s.workspaces[idx]), nil
}

func (s *Store) UpdateCheckResult(id string, res CheckResult) (types.PublicWorkspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.workspaces {
		if s.workspaces[i].ID == id {
			if res.AccountEmail != "" {
				s.workspaces[i].AccountEmail = res.AccountEmail
			}
			if res.AccountName != "" {
				s.workspaces[i].AccountName = res.AccountName
			}
			if res.Tier != "" {
				s.workspaces[i].Tier = res.Tier
			}
			s.workspaces[i].AgentCount = res.AgentCount
			s.workspaces[i].LastStatus = res.Status
			s.workspaces[i].LastError = res.Error
			s.workspaces[i].LastCheckedAt = time.Now().Unix()
			if err := s.saveLocked(); err != nil {
				return types.PublicWorkspace{}, err
			}
			return toPublic(s.workspaces[i]), nil
		}
	}
	return types.PublicWorkspace{}, ErrNotFound
}

func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range s.workspaces {
		if s.workspaces[i].ID == id {
			s.workspaces = append(s.workspaces[:i], s.workspaces[i+1:]...)
			return s.saveLocked()
		}
	}
	return ErrNotFound
}
