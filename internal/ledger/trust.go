package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// The trust store lives inside the .git folder, so it is never committed
// and never travels with a clone. Each approval is tied to the SHA-256 of
// the exact command text: if the command changes, it is no longer trusted.

// TrustedCommand is one approval.
type TrustedCommand struct {
	Command    string `json:"command"`
	ApprovedAt string `json:"approved_at"`
}

// TrustStore maps a command's SHA-256 to its approval.
type TrustStore struct {
	Approved map[string]TrustedCommand `json:"approved"`
	path     string
}

// CommandHash returns the hex SHA-256 of a command's exact text.
func CommandHash(command string) string {
	sum := sha256.Sum256([]byte(command))
	return hex.EncodeToString(sum[:])
}

func trustPath(root string) (string, error) {
	common, err := gitCommonDir(root)
	if err != nil {
		return "", err
	}
	return filepath.Join(common, "markline", "trust.json"), nil
}

// LoadTrust reads the trust store (an empty one if none exists yet).
func LoadTrust(root string) (*TrustStore, error) {
	p, err := trustPath(root)
	if err != nil {
		return nil, err
	}
	ts := &TrustStore{Approved: map[string]TrustedCommand{}, path: p}
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return ts, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, ts); err != nil {
		return nil, err
	}
	if ts.Approved == nil {
		ts.Approved = map[string]TrustedCommand{}
	}
	return ts, nil
}

// IsTrusted reports whether this exact command text was approved.
func (t *TrustStore) IsTrusted(command string) bool {
	_, ok := t.Approved[CommandHash(command)]
	return ok
}

// Approve records approval of a command. Only the CLI calls this, and only
// after a person confirmed it in an interactive terminal.
func (t *TrustStore) Approve(command string) {
	t.Approved[CommandHash(command)] = TrustedCommand{Command: command, ApprovedAt: now()}
}

// Revoke removes an approval.
func (t *TrustStore) Revoke(command string) {
	delete(t.Approved, CommandHash(command))
}

// Save writes the trust store.
func (t *TrustStore) Save() error {
	if err := os.MkdirAll(filepath.Dir(t.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(t.path, append(data, '\n'))
}

// CommandStatus describes one configured command and whether it is trusted.
type CommandStatus struct {
	Kind    string `json:"kind"` // "check" or "hook"
	Name    string `json:"name"`
	Command string `json:"command"`
	SHA256  string `json:"sha256"`
	Trusted bool   `json:"trusted"`
}

// ConfiguredCommands lists every check and hook in the config with its trust state.
func ConfiguredCommands(cfg *Config, ts *TrustStore) []CommandStatus {
	var out []CommandStatus
	for _, c := range cfg.Checks {
		out = append(out, CommandStatus{"check", c.Name, c.Run, CommandHash(c.Run), ts.IsTrusted(c.Run)})
	}
	hooks := map[string]string{"on_submit": cfg.Hooks.OnSubmit, "on_land": cfg.Hooks.OnLand}
	names := []string{"on_submit", "on_land"}
	sort.Strings(names)
	for _, n := range names {
		if hooks[n] != "" {
			out = append(out, CommandStatus{"hook", n, hooks[n], CommandHash(hooks[n]), ts.IsTrusted(hooks[n])})
		}
	}
	return out
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }
