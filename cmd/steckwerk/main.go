//go:build linux

// Command steckwerk is agent and server in one binary.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"code.jeanavril.com/jean/steckwerk/internal/agent"
	"code.jeanavril.com/jean/steckwerk/internal/l10n"
	"code.jeanavril.com/jean/steckwerk/internal/server"
	"code.jeanavril.com/jean/steckwerk/internal/version"
)

const usageEN = `steckwerk passes USB devices and GPIOs from a Raspberry Pi to a VM.

On the VM:
  steckwerk server       start the server (usually systemd does that)
  steckwerk password     set the password of the web UI
  steckwerk join-code    print a join code for a new agent

On the Pi:
  steckwerk join         join the server with a join code
  steckwerk agent        start the agent (usually systemd does that)

  steckwerk version

"steckwerk <command> -h" shows the settings. Each one also works as an
environment variable, e.g. STECKWERK_WEB for -web. The language (en or de)
is chosen in the web UI; STECKWERK_LANG sets it for the command line.
`

const usageDE = `steckwerk reicht USB-Geräte und GPIOs von einem Raspberry Pi an eine VM weiter.

Auf der VM:
  steckwerk server       Server starten (macht sonst systemd)
  steckwerk password     Passwort der Weboberfläche setzen
  steckwerk join-code    Beitrittscode für einen neuen Agenten ausgeben

Auf dem Pi:
  steckwerk join         mit einem Beitrittscode beim Server anmelden
  steckwerk agent        Agent starten (macht sonst systemd)

  steckwerk version

"steckwerk <Befehl> -h" zeigt die Einstellungen. Jede geht auch als
Umgebungsvariable, z. B. STECKWERK_WEB für -web. Die Sprache (en oder de)
wählt man in der Weboberfläche, STECKWERK_LANG setzt sie für die Befehlszeile.
`

func usage() string { return l10n.T(usageEN, usageDE) }

// pickLanguage sets the language of the command line: STECKWERK_LANG, else
// what was chosen in the web UI, as far as this machine knows it.
func pickLanguage() {
	if l10n.Set(os.Getenv("STECKWERK_LANG")) == nil {
		return
	}
	var st struct {
		Language string `json:"language"`
	}
	if b, err := os.ReadFile("/var/lib/steckwerk/state.json"); err == nil && json.Unmarshal(b, &st) == nil && l10n.Set(st.Language) == nil {
		return
	}
	if b, err := os.ReadFile("/var/lib/steckwerk-agent/language"); err == nil {
		_ = l10n.Set(strings.TrimSpace(string(b)))
	}
}

func main() {
	pickLanguage()
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage())
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, l10n.T("Error:", "Fehler:"), err)
		os.Exit(1)
	}
}

func run(ctx context.Context, command string, args []string) error {
	// Under systemd the journal adds the time.
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
		if a.Key == slog.TimeKey && os.Getenv("JOURNAL_STREAM") != "" {
			return slog.Attr{}
		}
		return a
	}}))
	switch command {
	case "server":
		cfg, err := serverConfig(command, args)
		if err != nil {
			return err
		}
		return server.Run(ctx, log, cfg)
	case "password":
		cfg, err := serverConfig(command, args)
		if err != nil {
			return err
		}
		pw, err := newPassword()
		if err != nil {
			return err
		}
		if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
			return err
		}
		if err := server.SetPassword(cfg.StateDir, pw); err != nil {
			return err
		}
		fmt.Println(l10n.T("Password set. Everybody signed in with a browser is signed out now.", "Passwort gesetzt. Alle Anmeldungen im Browser sind damit beendet."))
		return nil
	case "join-code":
		cfg, err := serverConfig(command, args)
		if err != nil {
			return err
		}
		code, expires, err := server.JoinCode(cfg)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, l10n.T("Valid once, until %s. On the Pi, enter: sudo steckwerk join\n", "Gilt einmal und bis %s. Auf dem Pi eingeben: sudo steckwerk join\n"), expires.Format("15:04"))
		fmt.Println(code)
		return nil
	case "agent":
		cfg, err := agentConfig(command, args)
		if err != nil {
			return err
		}
		return agent.Run(ctx, log, cfg)
	case "join":
		cfg, err := agentConfig(command, args)
		if err != nil {
			return err
		}
		fmt.Fprint(os.Stderr, l10n.T("Join code: ", "Beitrittscode: "))
		code, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if err := agent.Join(ctx, cfg, code); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, l10n.T("Joined.", "Beigetreten."))
		return nil
	case "version":
		fmt.Println(version.Version)
		return nil
	case "help", "-h", "--help":
		fmt.Print(usage())
		return nil
	}
	return fmt.Errorf(l10n.T("unknown command %q, see: steckwerk help", "unbekannter Befehl %q, siehe: steckwerk help"), command)
}

// parse reads args; every flag -x-y defaults to STECKWERK_X_Y if that is set.
func parse(command string, args []string, define func(*flag.FlagSet)) error {
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	define(fs)
	var err error
	fs.VisitAll(func(f *flag.Flag) {
		name := "STECKWERK_" + strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))
		if v, ok := os.LookupEnv(name); ok {
			err = errors.Join(err, f.Value.Set(v))
		}
	})
	if err != nil {
		return err
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf(l10n.T("unexpected: %q", "unerwartet: %q"), fs.Arg(0))
	}
	return nil
}

func serverConfig(command string, args []string) (server.Config, error) {
	var c server.Config
	host, _ := os.Hostname()
	err := parse(command, args, func(fs *flag.FlagSet) {
		fs.StringVar(&c.StateDir, "state", "/var/lib/steckwerk", l10n.T("directory for rules, password and keys", "Ordner für Regeln, Passwort und Schlüssel"))
		fs.StringVar(&c.RuntimeDir, "run", "/run/steckwerk", l10n.T("directory for current links", "Ordner für laufende Verbindungen"))
		fs.StringVar(&c.PublicHost, "host", host, l10n.T("name under which the agents reach this machine", "Name, unter dem die Agenten diese Maschine erreichen"))
		fs.StringVar(&c.AgentAddr, "agents", ":7240", l10n.T("address for controlling the agents (TLS)", "Adresse für die Steuerung der Agenten (TLS)"))
		fs.StringVar(&c.DataAddr, "data", ":7241", l10n.T("address for the USB data", "Adresse für die USB-Daten"))
		fs.StringVar(&c.WebAddr, "web", ":7242", l10n.T("address of the web UI", "Adresse der Weboberfläche"))
		fs.StringVar(&c.LocalAddr, "local", "127.0.0.1:7243", l10n.T("address for Moonraker, on this machine only", "Adresse für Moonraker, nur auf dieser Maschine"))
		fs.StringVar(&c.ControlSocket, "control-socket", "/run/steckwerk/control.sock", l10n.T("socket for programs of root on this machine; empty = none", "Socket für Programme von root auf dieser Maschine, leer = keiner"))
		fs.StringVar(&c.OctoPrint, "octoprint", "", l10n.T("address of OctoPrint; its prints lock disconnecting devices; empty = none", "Adresse von OctoPrint, seine Drucke sperren das Lösen von Geräten, leer = keins"))
		fs.StringVar(&c.OctoPrintKey, "octoprint-key-file", "", l10n.T("file with an OctoPrint API key that may read the status", "Datei mit einem API-Schlüssel für OctoPrint, der den Status lesen darf"))
		fs.StringVar(&c.Moonraker, "moonraker", "http://127.0.0.1:7125", l10n.T("address of Moonraker; empty = no lock while printing", "Adresse von Moonraker, leer = keine Sperre beim Drucken"))
	})
	return c, err
}

func agentConfig(command string, args []string) (agent.Config, error) {
	c := agent.Config{Root: "/"}
	err := parse(command, args, func(fs *flag.FlagSet) {
		fs.StringVar(&c.StateDir, "state", "/var/lib/steckwerk-agent", l10n.T("directory for token and GPIO list", "Ordner für Token und GPIO-Liste"))
		fs.StringVar(&c.RuntimeDir, "run", "/run/steckwerk-agent", l10n.T("directory for current links", "Ordner für laufende Verbindungen"))
		fs.StringVar(&c.GPIOChip, "gpiochip", "/dev/gpiochip0", "GPIO-Chip")
	})
	return c, err
}

// newPassword asks twice on a terminal and reads one line otherwise.
func newPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fmt.Fprint(os.Stderr, l10n.T("New password: ", "Neues Passwort: "))
	a, err := term.ReadPassword(fd)
	fmt.Fprint(os.Stderr, l10n.T("\nAgain: ", "\nNoch einmal: "))
	if err != nil {
		return "", err
	}
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(a) != string(b) {
		return "", errors.New(l10n.T("the entries differ", "die Eingaben sind verschieden"))
	}
	return string(a), nil
}
