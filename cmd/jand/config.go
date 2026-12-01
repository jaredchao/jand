package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jaredchao/jand/internal/transfer"
)

// edition is set by the release build with -X main.edition=cn or global.
// An ordinary go build produces the domestic edition.
var edition = "cn"

const domesticRelay = "https://jand.zhou-wei.com"
const globalRelay = "https://jand-global.zhou-wei.com"

func international() bool { return edition == "global" }

func message(zh, en string) string {
	if international() {
		return en
	}
	return zh
}

func defaultRelay() string { return message(domesticRelay, globalRelay) }

// clientConfig is $JAND_HOME/config.json: this machine's defaults. It never
// changes the protocol or what the peer sees; flags and environment
// variables override it.
type clientConfig struct {
	Relay  string `json:"relay,omitempty"`
	OutDir string `json:"out_dir,omitempty"`
	// AccessTokenFile names a file holding the relay access token, so the
	// config itself never contains the secret and can be shown to others.
	AccessTokenFile string `json:"access_token_file,omitempty"`
	Chat            struct {
		DefaultBudget   int      `json:"default_budget,omitempty"`
		RecvWake        []string `json:"recv_wake,omitempty"`
		DefaultWorkflow string   `json:"default_workflow,omitempty"`
		// WakeMode says how this machine's agent waits for chat events:
		// background or poll. jand help agent prints only that way; empty prints both.
		WakeMode string `json:"wake_mode,omitempty"`
		// Advance is how this machine moves on to a chat's planned goals when
		// send --chat or chat join does not say: ask, auto or a duration.
		Advance string `json:"advance,omitempty"`
		// Page is what happens to the chat's page in a browser: open (the
		// default), update or off. See page.go.
		Page string `json:"page,omitempty"`
	} `json:"chat"`
}

func clientConfigPath() string {
	return filepath.Join(transfer.HomeDir(), "config.json")
}

// loadClientConfig reads the config file; a missing file is an empty config.
func loadClientConfig() (clientConfig, error) {
	var c clientConfig
	data, err := os.ReadFile(clientConfigPath())
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, fmt.Errorf("%s: %w", clientConfigPath(), err)
	}
	if c.Chat.DefaultBudget < 0 || c.Chat.DefaultBudget > transfer.MaxChatBudget {
		return c, fmt.Errorf("%s: chat.default_budget must be between 1 and %d", clientConfigPath(), transfer.MaxChatBudget)
	}
	if c.Chat.WakeMode != "" && !slices.Contains(wakeModes, c.Chat.WakeMode) {
		return c, fmt.Errorf("%s: chat.wake_mode must be background or poll", clientConfigPath())
	}
	if c.Chat.Page != "" && !slices.Contains(pageModes, c.Chat.Page) {
		return c, fmt.Errorf("%s: chat.page must be open, update or off", clientConfigPath())
	}
	if _, err := transfer.ParseAdvance(c.Chat.Advance); err != nil {
		return c, fmt.Errorf("%s: chat.%w", clientConfigPath(), err)
	}
	for _, k := range c.Chat.RecvWake {
		if !slices.Contains(transfer.MessageKinds, k) {
			return c, fmt.Errorf("%s: unknown message kind %q in chat.recv_wake", clientConfigPath(), k)
		}
	}
	return c, nil
}

// relayURL applies the precedence flag > JAND_RELAY > config > default.
func (c clientConfig) relayURL(flagValue string, flagSet bool) (string, string) {
	switch {
	case flagSet:
		return flagValue, "--relay"
	case os.Getenv("JAND_RELAY") != "":
		return os.Getenv("JAND_RELAY"), "JAND_RELAY"
	case c.Relay != "":
		return c.Relay, "config"
	}
	return defaultRelay(), "default"
}

// accessToken applies the precedence JAND_ACCESS_TOKEN > config file > none.
func (c clientConfig) accessToken() (string, string, error) {
	if t := strings.TrimSpace(os.Getenv("JAND_ACCESS_TOKEN")); t != "" {
		return t, "JAND_ACCESS_TOKEN", nil
	}
	if c.AccessTokenFile == "" {
		return "", "none", nil
	}
	data, err := os.ReadFile(c.AccessTokenFile)
	if err != nil {
		return "", "", fmt.Errorf("%s: access_token_file: %w", clientConfigPath(), err)
	}
	t := strings.TrimSpace(string(data))
	if t == "" {
		return "", "", fmt.Errorf("%s: access_token_file %s is empty", clientConfigPath(), c.AccessTokenFile)
	}
	return t, "config", nil
}

// configCommand prints where each effective client setting comes from.
func configCommand(args []string, out, stderr io.Writer) int {
	if len(args) > 0 && args[0] != "--json" {
		fmt.Fprintln(stderr, "usage: jand config [--json]   (prints the effective client configuration)")
		return 2
	}
	c, err := loadClientConfig()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	relay, source := c.relayURL("", false)
	outDir, outSource := "received", "default"
	if c.OutDir != "" {
		outDir, outSource = c.OutDir, "config"
	}
	// The token itself is never printed, only whether one will be sent.
	_, accessSource, err := c.accessToken()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	view := map[string]any{
		"edition":          edition,
		"language":         message("zh-CN", "en"),
		"access_token":     accessSource,
		"config_file":      clientConfigPath(),
		"state_dir":        transfer.DefaultStateDir(),
		"workflow_dir":     transfer.WorkflowDir(),
		"relay":            relay,
		"relay_source":     source,
		"out_dir":          outDir,
		"out_dir_source":   outSource,
		"default_budget":   c.Chat.DefaultBudget,
		"recv_wake":        c.Chat.RecvWake,
		"default_workflow": c.Chat.DefaultWorkflow,
		"wake_mode":        c.Chat.WakeMode,
		"advance":          c.Chat.Advance,
		"page":             c.pageMode(),
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.Encode(view)
	return 0
}
