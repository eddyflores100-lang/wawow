// wawow — read-only, encrypted WhatsApp context for AI (MCP).
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mdp/qrterminal/v3"

	"github.com/aysakaysa/wawow/internal/agent"
	"github.com/aysakaysa/wawow/internal/audit"
	"github.com/aysakaysa/wawow/internal/config"
	"github.com/aysakaysa/wawow/internal/cryptox"
	"github.com/aysakaysa/wawow/internal/daemon"
	"github.com/aysakaysa/wawow/internal/ingest"
	"github.com/aysakaysa/wawow/internal/keychain"
	"github.com/aysakaysa/wawow/internal/lock"
	"github.com/aysakaysa/wawow/internal/logx"
	"github.com/aysakaysa/wawow/internal/mcp"
	"github.com/aysakaysa/wawow/internal/media"
	"github.com/aysakaysa/wawow/internal/paths"
	"github.com/aysakaysa/wawow/internal/store"
)

const usage = `wawow — read-only WhatsApp context for AI

Usage: wawow <command> [flags]

  setup            one-step install: pair (QR in browser), start the collector, register with Claude
  login            pair as a linked device (QR) and pull initial history
  run              collector daemon (used by the LaunchAgent)
  mcp              MCP server over stdio (read-only; launched by Claude)
  backfill         pull older history from your phone: --chat <name|jid> | --all [--until YYYY-MM-DD]
  status           connection, freshness, counts, backfill progress
  install-agent    install + start the LaunchAgent for 'run'
  uninstall-agent  stop + remove the LaunchAgent
  logout           unlink this device from WhatsApp (keeps data)
  wipe             delete all data and the Keychain key, and unlink
  config           print the effective config
  version          print version

Data: $WAWOW_HOME or ~/Library/Application Support/wawow
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "login":
		err = cmdLogin(args)
	case "setup":
		err = cmdSetup(args)
	case "run":
		err = cmdRun(args)
	case "mcp":
		err = cmdMCP(args)
	case "backfill":
		err = cmdBackfill(args)
	case "status":
		err = cmdStatus(args)
	case "install-agent":
		err = cmdInstallAgent(args)
	case "uninstall-agent":
		err = agent.Uninstall()
		if err == nil {
			fmt.Println("LaunchAgent removed.")
		}
	case "logout":
		err = cmdLogout(args)
	case "wipe":
		err = cmdWipe(args)
	case "config":
		err = cmdConfig(args)
	case "version", "--version", "-v":
		fmt.Println("wawow", mcp.Version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		var ex exitErr
		if errors.As(err, &ex) {
			fmt.Fprintln(os.Stderr, "wawow:", ex.err)
			os.Exit(ex.code)
		}
		fmt.Fprintln(os.Stderr, "wawow:", err)
		os.Exit(1)
	}
}

type exitErr struct {
	code int
	err  error
}

func (e exitErr) Error() string { return e.err.Error() }

// ---- shared setup ----

type env struct {
	dirs paths.Dirs
	cfg  config.Config
	log  *slog.Logger
}

func setup(logTo io.Writer) (env, error) {
	dirs, err := paths.Resolve()
	if err != nil {
		return env{}, err
	}
	if err := dirs.Ensure(); err != nil {
		return env{}, err
	}
	log := logx.New(logTo, slog.LevelInfo)
	if w := dirs.CloudSyncWarning(); w != "" {
		log.Warn("cloud-synced data directory", "path", dirs.Root)
		fmt.Fprintln(os.Stderr, "WARNING:", w)
	}
	cfg, err := config.Load(dirs.Config)
	if err != nil {
		return env{}, err
	}
	return env{dirs: dirs, cfg: cfg, log: log}, nil
}

func signalCtx() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// ---- login ----

func cmdLogin(args []string) error {
	fs := flag.NewFlagSet("login", flag.ExitOnError)
	wait := fs.Duration("history-idle", 90*time.Second, "stop after no history arrives for this long")
	browser := fs.Bool("browser", true, "also show the QR on a local, self-refreshing page in your browser (file://, deleted after pairing); --browser=false for terminal only")
	_ = fs.Parse(args)
	_, err := login(*browser, *wait, true)
	return err
}

// login pairs this Mac as a linked device (if not already paired) and waits
// for the initial history sync. It reports whether a new pairing happened.
func login(browser bool, waitIdle time.Duration, printNext bool) (bool, error) {
	wait := &waitIdle
	e, err := setup(os.Stderr)
	if err != nil {
		return false, err
	}
	key, created, err := keychain.GetOrCreate()
	if err != nil {
		return false, err
	}
	if created {
		fmt.Println("✓ Created a new encryption key in your macOS Keychain (service \"wawow\").")
	}
	l, err := lock.TryAcquire(e.dirs.Lock)
	if err != nil {
		return false, fmt.Errorf("%w — stop it first: wawow uninstall-agent", err)
	}
	defer l.Release()

	ctx, cancel := signalCtx()
	defer cancel()
	d, err := daemon.Open(ctx, e.dirs, e.cfg, key, e.log)
	if err != nil {
		return false, err
	}
	defer d.Close()

	if d.Cli.HasSession() {
		pn, _ := d.Cli.Me()
		fmt.Printf("✓ Already paired as +%s (run `wawow logout` first to link a different number).\n", pn.User)
		return false, nil
	}
	qr, err := d.Cli.PairQR(ctx)
	if err != nil {
		return false, err
	}
	if err := d.Cli.Connect(); err != nil {
		return false, err
	}
	fmt.Println("\nOn your phone open WhatsApp → Linked devices → Link a device, and scan the QR")
	fmt.Println("(a browser tab with the QR opens too; it is a local file and is deleted after pairing):")
	var page *qrPage
	if browser {
		page = newQRPage(filepath.Join(e.dirs.Root, "pair"))
		defer page.cleanup()
	}
	paired := false
	for item := range qr {
		switch item.Event {
		case "code":
			if page != nil {
				if err := page.show(item.Code); err != nil {
					fmt.Fprintln(os.Stderr, "browser QR:", err)
				}
			}
			fmt.Println()
			qrterminal.GenerateHalfBlock(item.Code, qrterminal.L, os.Stdout)
			fmt.Println("(the code refreshes every ~20s; Ctrl-C to abort)")
		case "success":
			paired = true
		case "timeout":
			return false, errors.New("QR code expired; run `wawow login` again")
		default:
			if item.Err != nil {
				return false, fmt.Errorf("pairing failed: %v", item.Err)
			}
			if item.Event != "" && item.Event != "success" {
				return false, fmt.Errorf("pairing failed: %s", item.Event)
			}
		}
		if paired {
			break
		}
	}
	if !paired {
		return false, errors.New("pairing did not complete")
	}
	if page != nil {
		page.done()
	}
	fmt.Println("\n✓ Paired. Keep your phone online while history arrives…")

	var chats, msgs int
	d.OnHistory = func(r ingest.HistoryResult) {
		for _, b := range r.Chats {
			chats++
			msgs += b.Inserted
		}
		fmt.Printf("\r  history: %s — %d messages stored so far   ", r.SyncType.String(), msgs)
	}
	start := time.Now()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
loop:
	for {
		select {
		case <-ctx.Done():
			fmt.Println("\nStopped early; the daemon will receive the rest.")
			break loop
		case <-tick.C:
			n, last := d.HistoryStats()
			if n == 0 && time.Since(start) > 5*time.Minute {
				fmt.Println("\nNo history received yet; the daemon will keep listening.")
				break loop
			}
			if n > 0 && time.Since(time.Unix(last, 0)) > *wait {
				break loop
			}
		}
	}
	fmt.Println("\nSyncing groups and contacts…")
	rctx, rcancel := context.WithTimeout(context.Background(), 2*time.Minute)
	d.Reconcile(rctx)
	rcancel()
	fmt.Printf("\n✓ Done: %d messages stored.\n", msgs)
	if printNext {
		fmt.Printf("\nNext:\n  wawow install-agent                       # keep collecting in the background\n  claude mcp add --scope user wawow -- %s mcp\n(or just run `wawow setup`, which does both)\n", exePath())
	}
	return true, nil
}

// ---- run ----

func cmdRun(args []string) error {
	e, err := setup(os.Stderr)
	if err != nil {
		return err
	}
	key, err := keychain.Get()
	if err != nil {
		return exitErr{0, err} // don't let launchd restart-loop before login
	}
	l, err := lock.TryAcquire(e.dirs.Lock)
	if err != nil {
		return err
	}
	defer l.Release()
	ctx, cancel := signalCtx()
	defer cancel()
	d, err := daemon.Open(ctx, e.dirs, e.cfg, key, e.log)
	if err != nil {
		return err
	}
	defer d.Close()
	e.log.Info("collector starting", "version", mcp.Version)
	err = d.Run(ctx)
	switch {
	case err == nil || errors.Is(err, context.Canceled):
		return nil
	case errors.Is(err, daemon.ErrLoggedOut), errors.Is(err, daemon.ErrNotLoggedIn):
		return exitErr{0, err} // exit 0: launchd must not restart
	}
	return err
}

// ---- mcp ----

func cmdMCP(args []string) error {
	dirs, err := paths.Resolve()
	if err != nil {
		return err
	}
	if err := dirs.Ensure(); err != nil {
		return err
	}
	lf, err := os.OpenFile(filepath.Join(dirs.Logs, "mcp.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer lf.Close()
	log := logx.New(lf, slog.LevelInfo)
	cfg, err := config.Load(dirs.Config)
	if err != nil {
		return err
	}
	key, err := keychain.Get()
	if err != nil {
		return err
	}
	r, err := store.OpenReader(dirs.Data, cryptox.Derive(key, cryptox.PurposeData))
	if err != nil {
		return err
	}
	defer r.Close()
	a, err := audit.Open(dirs.Audit, cryptox.Derive(key, cryptox.PurposeAudit))
	if err != nil {
		return err
	}
	defer a.Close()
	ms := media.Store{Dir: dirs.Media, Key: cryptox.Derive(key, cryptox.PurposeMedia)}
	ctx, cancel := signalCtx()
	defer cancel()
	log.Info("mcp server starting", "version", mcp.Version)
	return mcp.New(r, a, cfg, ms, log).Run(ctx)
}

// ---- backfill ----

func cmdBackfill(args []string) error {
	fs := flag.NewFlagSet("backfill", flag.ExitOnError)
	chat := fs.String("chat", "", "chat name, phone or JID")
	all := fs.Bool("all", false, "every chat")
	until := fs.String("until", "", "stop once messages reach this date (YYYY-MM-DD)")
	_ = fs.Parse(args)
	if (*chat == "") == !*all {
		return errors.New("use exactly one of --chat <name|jid> or --all")
	}
	e, err := setup(os.Stderr)
	if err != nil {
		return err
	}
	key, err := keychain.Get()
	if err != nil {
		return err
	}
	var untilTS int64
	if *until != "" {
		t, err := time.ParseInLocation("2006-01-02", *until, e.cfg.Location)
		if err != nil {
			return fmt.Errorf("--until: %w", err)
		}
		untilTS = t.Unix()
	}
	dataKey := cryptox.Derive(key, cryptox.PurposeData)
	w, err := store.OpenWriter(e.dirs.Data, dataKey)
	if err != nil {
		return err
	}
	var targets []string
	if *all {
		chats, err := w.AllChats()
		if err != nil {
			w.Close()
			return err
		}
		for j := range chats {
			if strings.HasSuffix(j, "@g.us") || strings.HasSuffix(j, "@s.whatsapp.net") || strings.HasSuffix(j, "@lid") {
				targets = append(targets, j)
			}
		}
	} else {
		r, err := store.OpenReader(e.dirs.Data, dataKey)
		if err != nil {
			w.Close()
			return err
		}
		cands, err := r.ResolveChat(*chat)
		r.Close()
		if err != nil {
			w.Close()
			return err
		}
		if len(cands) != 1 {
			w.Close()
			var b strings.Builder
			fmt.Fprintf(&b, "%q matches %d chats", *chat, len(cands))
			for _, c := range cands {
				fmt.Fprintf(&b, "\n  %s  %s", c.JID, c.Name)
			}
			return errors.New(b.String())
		}
		targets = []string{cands[0].JID}
	}
	prio := 10
	if *all {
		prio = 5
	}
	for _, t := range targets {
		if err := w.EnqueueBackfill(t, untilTS, prio); err != nil {
			w.Close()
			return err
		}
	}
	w.Close()
	fmt.Printf("Queued %d chat(s) for backfill.\n", len(targets))

	l, err := lock.TryAcquire(e.dirs.Lock)
	if errors.Is(err, lock.ErrHeld) {
		fmt.Println("The collector daemon is running and will process the queue (one request every few seconds).\nWatch progress with: wawow status")
		return nil
	} else if err != nil {
		return err
	}
	defer l.Release()
	fmt.Println("Daemon not running: backfilling now (phone must be online; Ctrl-C to stop, progress is saved)…")
	ctx, cancel := signalCtx()
	defer cancel()
	d, err := daemon.Open(ctx, e.dirs, e.cfg, key, e.log)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.BackfillOnly(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	fmt.Println("Backfill queue finished.")
	return nil
}

// ---- status ----

func cmdStatus(args []string) error {
	e, err := setup(io.Discard)
	if err != nil {
		return err
	}
	key, err := keychain.Get()
	if err != nil {
		return err
	}
	r, err := store.OpenReader(e.dirs.Data, cryptox.Derive(key, cryptox.PurposeData))
	if err != nil {
		return err
	}
	defer r.Close()
	s := mcp.New(r, nil, e.cfg, media.Store{}, e.log)
	fmt.Print(s.StatusText())
	running := "no"
	if lock.Held(e.dirs.Lock) {
		running = "yes"
	}
	ag := "not installed"
	if agent.Installed() {
		ag = "installed"
		if agent.Loaded() {
			ag += ", loaded"
		}
	}
	fmt.Printf("collector process: %s   LaunchAgent: %s\ndata dir: %s\n", running, ag, e.dirs.Root)
	return nil
}

// ---- install-agent ----

func exePath() string {
	p, err := os.Executable()
	if err != nil {
		return "wawow"
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

func cmdInstallAgent(args []string) error {
	e, err := setup(io.Discard)
	if err != nil {
		return err
	}
	if _, err := keychain.Get(); err != nil {
		return err
	}
	home := os.Getenv("WAWOW_HOME")
	if err := agent.Install(exePath(), e.dirs.Logs, home); err != nil {
		return err
	}
	fmt.Printf("✓ LaunchAgent installed (%s)\n  binary: %s\n  log:    %s\n", agent.PlistPath(), exePath(), filepath.Join(e.dirs.Logs, "daemon.log"))
	return nil
}

// ---- logout / wipe ----

func unlink(e env, key []byte) error {
	l, err := lock.TryAcquire(e.dirs.Lock)
	if err != nil {
		return err
	}
	defer l.Release()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d, err := daemon.Open(ctx, e.dirs, e.cfg, key, e.log)
	if err != nil {
		return err
	}
	defer d.Close()
	if !d.Cli.HasSession() {
		return nil
	}
	if err := d.Cli.Connect(); err != nil {
		return err
	}
	if err := d.WaitConnected(ctx); err != nil {
		return fmt.Errorf("could not connect to unlink: %w", err)
	}
	if err := d.Cli.Logout(ctx); err != nil {
		return err
	}
	_ = d.W.SetState("connection_state", "logged_out")
	return nil
}

func cmdLogout(args []string) error {
	e, err := setup(io.Discard)
	if err != nil {
		return err
	}
	key, err := keychain.Get()
	if err != nil {
		return err
	}
	if agent.Loaded() {
		fmt.Println("Stopping the LaunchAgent…")
		_ = agent.Stop()
		time.Sleep(2 * time.Second)
	}
	if err := unlink(e, key); err != nil {
		return fmt.Errorf("%w\nIf this persists, remove the device on your phone: Settings → Linked devices", err)
	}
	fmt.Println("✓ Unlinked. Your stored messages are kept; `wawow mcp` still works. Run `wawow login` to link again.")
	return nil
}

func cmdWipe(args []string) error {
	fs := flag.NewFlagSet("wipe", flag.ExitOnError)
	yes := fs.Bool("yes", false, "skip the confirmation prompt")
	_ = fs.Parse(args)
	dirs, err := paths.Resolve()
	if err != nil {
		return err
	}
	if !*yes {
		fmt.Printf("This permanently deletes %s, the Keychain key, and unlinks this device.\nType \"wipe\" to confirm: ", dirs.Root)
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(line) != "wipe" {
			return errors.New("aborted")
		}
	}
	_ = agent.Uninstall()
	time.Sleep(time.Second)
	if key, err := keychain.Get(); err == nil {
		if e, err := setup(io.Discard); err == nil {
			if err := unlink(e, key); err != nil {
				fmt.Fprintln(os.Stderr, "warning: could not unlink from WhatsApp:", err, "\n  remove it on your phone: Settings → Linked devices")
			}
		}
	}
	if err := os.RemoveAll(dirs.Root); err != nil {
		return err
	}
	if err := keychain.Delete(); err != nil {
		return err
	}
	fmt.Println("✓ Wiped: data directory, Keychain key and LaunchAgent removed.")
	return nil
}

func cmdConfig(args []string) error {
	e, err := setup(io.Discard)
	if err != nil {
		return err
	}
	fmt.Printf("# %s\n%s", e.dirs.Config, e.cfg.String())
	return nil
}
