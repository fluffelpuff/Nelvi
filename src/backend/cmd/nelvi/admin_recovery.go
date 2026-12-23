package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"nelvi/internal/config"
)

const adminRecoveryMaxPasswordBytes = 16 * 1024

func runAdminCommand(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		return errors.New(adminRecoveryUsage())
	}
	if args[0] != "reset-password" {
		return fmt.Errorf("unbekannter Admin-Befehl %q\n\n%s", args[0], adminRecoveryUsage())
	}
	return runAdminResetPassword(args[1:])
}

func runAdminResetPassword(args []string) error {
	if len(args) == 0 {
		return errors.New(adminResetPasswordUsage())
	}
	username := strings.TrimSpace(args[0])
	if username == "" || strings.HasPrefix(username, "-") {
		return errors.New(adminResetPasswordUsage())
	}

	var passwordFile string
	passwordStdin := false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--password-stdin":
			passwordStdin = true
		case arg == "--password-file":
			if i+1 >= len(args) {
				return errors.New("--password-file benötigt einen Pfad")
			}
			i++
			passwordFile = args[i]
		case strings.HasPrefix(arg, "--password-file="):
			passwordFile = strings.TrimPrefix(arg, "--password-file=")
		case arg == "--help" || arg == "-h":
			return errors.New(adminResetPasswordUsage())
		default:
			return fmt.Errorf("unbekannte Option %q\n\n%s", arg, adminResetPasswordUsage())
		}
	}
	if (passwordFile == "") == !passwordStdin {
		return errors.New("genau eine Passwortquelle ist erforderlich: --password-file oder --password-stdin")
	}

	cfg := config.Load()
	if coreAppearsOnline(cfg.Addr) {
		return errors.New("Nelvi scheint noch zu laufen. Für Offline-Recovery den Core zuerst stoppen und den Befehl anschließend in einem einmaligen Container/Prozess mit demselben Datenverzeichnis ausführen")
	}

	password, err := readRecoveryPassword(passwordFile, passwordStdin)
	if err != nil {
		return err
	}
	cfg.BootstrapUser = ""
	cfg.BootstrapPassword = ""
	dataStore, _, _, err := openConfiguredPersistence(cfg)
	if err != nil {
		return fmt.Errorf("Nelvi persistence: %w", err)
	}
	defer dataStore.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	user, err := dataStore.ResetAdministratorPassword(ctx, username, password)
	if err != nil {
		return err
	}
	fmt.Printf("Administrator %q wurde zurückgesetzt; bestehende Sitzungen und API-Tokens dieses Kontos wurden widerrufen.\n", user.Username)
	return nil
}

func readRecoveryPassword(passwordFile string, fromStdin bool) (string, error) {
	var raw []byte
	var err error
	if passwordFile != "" {
		raw, err = os.ReadFile(passwordFile)
		if err != nil {
			return "", fmt.Errorf("Passwortdatei lesen: %w", err)
		}
		if len(raw) > adminRecoveryMaxPasswordBytes {
			return "", errors.New("Passwortdatei ist zu groß")
		}
	} else if fromStdin {
		raw, err = io.ReadAll(io.LimitReader(os.Stdin, adminRecoveryMaxPasswordBytes+1))
		if err != nil {
			return "", fmt.Errorf("Passwort von stdin lesen: %w", err)
		}
		if len(raw) > adminRecoveryMaxPasswordBytes {
			return "", errors.New("Passworteingabe ist zu groß")
		}
	} else {
		return "", errors.New("keine Passwortquelle angegeben")
	}

	value := strings.TrimSuffix(string(raw), "\n")
	value = strings.TrimSuffix(value, "\r")
	if strings.ContainsAny(value, "\r\n\x00") {
		return "", errors.New("Passwortquelle muss genau eine Passwortzeile enthalten")
	}
	if len(value) < 10 {
		return "", errors.New("Passwort muss mindestens 10 Zeichen lang sein")
	}
	return value, nil
}

func coreAppearsOnline(addr string) bool {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		addr = ":8080"
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return false
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 250*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func adminRecoveryUsage() string {
	return "Verwendung: nelvi admin reset-password <benutzername> (--password-file <pfad> | --password-stdin)"
}

func adminResetPasswordUsage() string {
	return adminRecoveryUsage() + "\nDer Recovery-Befehl ist absichtlich offline: den laufenden Nelvi-Core vorher stoppen."
}
