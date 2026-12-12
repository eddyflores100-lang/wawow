// Package config loads config.toml.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	_ "time/tzdata" // timezone data embedded so LoadLocation never depends on the OS

	"github.com/BurntSushi/toml"
)

type Config struct {
	Timezone string  `toml:"timezone"`
	Chats    Chats   `toml:"chats"`
	History  History `toml:"history"`
	Media    Media   `toml:"media"`
	Privacy  Privacy `toml:"privacy"`
	MCP      MCP     `toml:"mcp"`

	Location *time.Location `toml:"-"`
}

type Chats struct {
	Mode          string   `toml:"mode"` // "all" | "allowlist"
	Include       []string `toml:"include"`
	Exclude       []string `toml:"exclude"`
	StoreStatuses bool     `toml:"store_statuses"`
}

type History struct {
	FullHistoryOnPair  bool `toml:"full_history_on_pair"`
	AutoBackfill       bool `toml:"auto_backfill"`
	RequestDelayMS     int  `toml:"request_delay_ms"`
	MaxRequestsPerChat int  `toml:"max_requests_per_chat"`
	MessagesPerRequest int  `toml:"messages_per_request"`
}

type Media struct {
	Enabled              bool     `toml:"enabled"`
	Types                []string `toml:"types"`
	MaxBytes             int64    `toml:"max_bytes"`
	DownloadHistoryMedia bool     `toml:"download_history_media"`
}

type Privacy struct {
	KeepDeletedContent  bool `toml:"keep_deleted_content"`
	StoreViewOnce       bool `toml:"store_view_once"`
	MaskNumbersInOutput bool `toml:"mask_numbers_in_output"`
	RespectDisappearing bool `toml:"respect_disappearing"`
}

type MCP struct {
	MaxMessagesPerCall int `toml:"max_messages_per_call"`
	MaxBodyChars       int `toml:"max_body_chars"`
}

func Default() Config {
	return Config{
		Timezone: "Asia/Kolkata",
		Chats:    Chats{Mode: "all", Include: []string{}, Exclude: []string{}},
		History: History{
			FullHistoryOnPair:  true,
			AutoBackfill:       true,
			RequestDelayMS:     3000,
			MaxRequestsPerChat: 200,
			MessagesPerRequest: 50,
		},
		Media: Media{
			Enabled:  true,
			Types:    []string{"image", "document"},
			MaxBytes: 10 << 20,
		},
		Privacy: Privacy{RespectDisappearing: true},
		MCP:     MCP{MaxMessagesPerCall: 500, MaxBodyChars: 2000},
	}
}

// Load reads path, writing a default file first if none exists.
func Load(path string) (Config, error) {
	cfg := Default()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if err := WriteDefault(path); err != nil {
			return cfg, err
		}
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return cfg, err
	}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", path, err)
	}
	return cfg, cfg.validate()
}

func (c *Config) validate() error {
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return fmt.Errorf("timezone %q: %w", c.Timezone, err)
	}
	c.Location = loc
	if c.Chats.Mode != "all" && c.Chats.Mode != "allowlist" {
		return fmt.Errorf(`chats.mode must be "all" or "allowlist", got %q`, c.Chats.Mode)
	}
	c.Privacy.StoreViewOnce = false // hard-coded: view-once content is never stored
	if c.History.RequestDelayMS < 1000 {
		c.History.RequestDelayMS = 1000
	}
	if c.History.MessagesPerRequest <= 0 || c.History.MessagesPerRequest > 50 {
		c.History.MessagesPerRequest = 50
	}
	if c.MCP.MaxMessagesPerCall <= 0 {
		c.MCP.MaxMessagesPerCall = 500
	}
	if c.MCP.MaxBodyChars <= 0 {
		c.MCP.MaxBodyChars = 2000
	}
	return nil
}

func (c Config) MediaTypeEnabled(t string) bool {
	if !c.Media.Enabled {
		return false
	}
	for _, x := range c.Media.Types {
		if strings.EqualFold(x, t) {
			return true
		}
	}
	return false
}

// String renders the effective config as TOML.
func (c Config) String() string {
	var b bytes.Buffer
	_ = toml.NewEncoder(&b).Encode(c)
	return b.String()
}

const defaultFile = `# wawow config — read-only WhatsApp context for AI
timezone = "Asia/Kolkata"

[chats]
mode = "all"            # "all" | "allowlist"
include = []            # used when mode = "allowlist" (chat JIDs or exact names)
exclude = []            # never stored; already-stored data is purged at daemon start
store_statuses = false  # status@broadcast updates

[history]
full_history_on_pair = true
auto_backfill = true
request_delay_ms = 3000
max_requests_per_chat = 200
messages_per_request = 50

[media]
enabled = true
types = ["image", "document"]
max_bytes = 10_485_760
download_history_media = false

[privacy]
keep_deleted_content = false
store_view_once = false        # hard-coded false
mask_numbers_in_output = false
respect_disappearing = true    # delete disappearing messages locally when they expire

[mcp]
max_messages_per_call = 500
max_body_chars = 2000
`

func WriteDefault(path string) error {
	return os.WriteFile(path, []byte(defaultFile), 0o600)
}
