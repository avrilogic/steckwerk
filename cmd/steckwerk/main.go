//go:build linux

// Command steckwerk is agent and server in one binary.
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
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"code.jeanavril.com/jean/steckwerk/internal/agent"
	"code.jeanavril.com/jean/steckwerk/internal/server"
	"code.jeanavril.com/jean/steckwerk/internal/version"
)

const usage = `steckwerk reicht USB-Geräte und GPIOs von einem Raspberry Pi an eine VM weiter.

Auf der VM:
  steckwerk server       Server starten (macht sonst systemd)
  steckwerk password     Passwort der Weboberfläche setzen
  steckwerk join-code    Beitrittscode für einen neuen Agenten ausgeben

Auf dem Pi:
  steckwerk join         mit einem Beitrittscode beim Server anmelden
  steckwerk agent        Agent starten (macht sonst systemd)

  steckwerk version

"steckwerk <Befehl> -h" zeigt die Einstellungen. Jede geht auch als
Umgebungsvariable, z. B. STECKWERK_WEB für -web.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "Fehler:", err)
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
		fmt.Println("Passwort gesetzt. Alle Anmeldungen im Browser sind damit beendet.")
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
		fmt.Fprintf(os.Stderr, "Gilt einmal und bis %s. Auf dem Pi eingeben: sudo steckwerk join\n", expires.Format("15:04"))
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
		fmt.Fprint(os.Stderr, "Beitrittscode: ")
		code, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if err := agent.Join(ctx, cfg, code); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Beigetreten.")
		return nil
	case "version":
		fmt.Println(version.Version)
		return nil
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	}
	return fmt.Errorf("unbekannter Befehl %q, siehe: steckwerk help", command)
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
		return fmt.Errorf("unerwartet: %q", fs.Arg(0))
	}
	return nil
}

func serverConfig(command string, args []string) (server.Config, error) {
	var c server.Config
	host, _ := os.Hostname()
	err := parse(command, args, func(fs *flag.FlagSet) {
		fs.StringVar(&c.StateDir, "state", "/var/lib/steckwerk", "Ordner für Regeln, Passwort und Schlüssel")
		fs.StringVar(&c.RuntimeDir, "run", "/run/steckwerk", "Ordner für laufende Verbindungen")
		fs.StringVar(&c.PublicHost, "host", host, "Name, unter dem die Agenten diese Maschine erreichen")
		fs.StringVar(&c.AgentAddr, "agents", ":7240", "Adresse für die Steuerung der Agenten (TLS)")
		fs.StringVar(&c.DataAddr, "data", ":7241", "Adresse für die USB-Daten")
		fs.StringVar(&c.WebAddr, "web", ":7242", "Adresse der Weboberfläche")
		fs.StringVar(&c.LocalAddr, "local", "127.0.0.1:7243", "Adresse für Moonraker, nur auf dieser Maschine")
		fs.StringVar(&c.Moonraker, "moonraker", "http://127.0.0.1:7125", "Adresse von Moonraker, leer = keine Sperre beim Drucken")
	})
	return c, err
}

func agentConfig(command string, args []string) (agent.Config, error) {
	c := agent.Config{Root: "/"}
	err := parse(command, args, func(fs *flag.FlagSet) {
		fs.StringVar(&c.StateDir, "state", "/var/lib/steckwerk-agent", "Ordner für Token und GPIO-Liste")
		fs.StringVar(&c.RuntimeDir, "run", "/run/steckwerk-agent", "Ordner für laufende Verbindungen")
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
	fmt.Fprint(os.Stderr, "Neues Passwort: ")
	a, err := term.ReadPassword(fd)
	fmt.Fprint(os.Stderr, "\nNoch einmal: ")
	if err != nil {
		return "", err
	}
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(a) != string(b) {
		return "", errors.New("die Eingaben sind verschieden")
	}
	return string(a), nil
}
