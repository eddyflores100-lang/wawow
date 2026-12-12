// Package agent installs the launchd LaunchAgent that keeps `wawow run` alive.
package agent

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"text/template"
	"time"
)

const Label = "dev.wawow.collector"

//go:embed plist.tmpl
var plistTmpl string

func PlistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", Label+".plist")
}

func domain() string { return "gui/" + strconv.Itoa(os.Getuid()) }

// Install writes the plist and (re)loads it.
func Install(exe, logs, home string) error {
	t := template.Must(template.New("plist").Parse(plistTmpl))
	var b strings.Builder
	if err := t.Execute(&b, map[string]string{"Exe": exe, "Logs": logs, "Home": home}); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(PlistPath()), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(PlistPath(), []byte(b.String()), 0o644); err != nil {
		return err
	}
	_ = Stop()
	for i := 0; i < 40 && Loaded(); i++ { // bootout is asynchronous
		time.Sleep(250 * time.Millisecond)
	}
	out, err := exec.Command("launchctl", "bootstrap", domain(), PlistPath()).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl bootstrap: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Stop unloads the agent if loaded (keeps the plist).
func Stop() error {
	out, err := exec.Command("launchctl", "bootout", domain()+"/"+Label).CombinedOutput()
	if err != nil && !strings.Contains(string(out), "No such process") && !strings.Contains(string(out), "Could not find") {
		return fmt.Errorf("launchctl bootout: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// Uninstall unloads and removes the plist.
func Uninstall() error {
	_ = Stop()
	err := os.Remove(PlistPath())
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func Installed() bool {
	_, err := os.Stat(PlistPath())
	return err == nil
}

// Loaded reports whether launchd currently knows the agent.
func Loaded() bool {
	return exec.Command("launchctl", "print", domain()+"/"+Label).Run() == nil
}
