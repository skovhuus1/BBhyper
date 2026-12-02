package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const consoleLanguagePath = "/var/lib/bbhyper/console-language"

func readConsoleLanguage(path string, locale string) string {
	if saved, err := os.ReadFile(path); err == nil {
		language := strings.TrimSpace(string(saved))
		if language == "da" || language == "en" {
			return language
		}
	}
	locale = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(locale)), "-", "_")
	locale, _, _ = strings.Cut(locale, ".")
	if locale == "da" || strings.HasPrefix(locale, "da_") {
		return "da"
	}
	return "en"
}

func systemConsoleLocale() string {
	for _, path := range []string{"/etc/locale.conf", "/etc/default/locale"} {
		file, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(file), "\n") {
			if option, ok := strings.CutPrefix(line, "LANG="); ok {
				if value := strings.Trim(strings.TrimSpace(option), "\"'"); value != "" {
					return value
				}
			}
		}
	}
	return os.Getenv("LANG")
}

func saveConsoleLanguage(path, language string) error {
	pending, err := os.CreateTemp(filepath.Dir(path), ".console-language-*")
	if err != nil {
		return err
	}
	defer os.Remove(pending.Name())
	_, writeErr := fmt.Fprintln(pending, language)
	closeErr := pending.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(pending.Name(), path)
}

func (s consoleScreen) text(danish, english string) string {
	if s.language == "da" {
		return danish
	}
	return english
}

func (s *consoleScreen) changeLanguage() {
	s.language = s.text("en", "da")
	s.detailTitle, s.confirm = "", false
	if err := saveConsoleLanguage(s.languagePath, s.language); err != nil {
		s.show(s.text("Sprogvalg kunne ikke gemmes", "Language setting could not be saved"), err.Error())
	}
}
