package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

func runLocalConsole(ctx context.Context) error {
	fd := int(os.Stdin.Fd())
	mode, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return fmt.Errorf("open BBHyper console terminal: %w", err)
	}
	raw := *mode
	raw.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Iflag &^= unix.ICRNL | unix.IXON
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &raw); err != nil {
		return fmt.Errorf("enable BBHyper console input: %w", err)
	}
	fmt.Fprint(os.Stdout, "\x1b[?25l")
	defer func() {
		fmt.Fprint(os.Stdout, "\x1b[0m\x1b[?25h\x1b[H\x1b[2J")
		_ = unix.IoctlSetTermios(fd, unix.TCSETS, mode)
	}()

	cmdline, _ := os.ReadFile("/proc/cmdline")
	screen := consoleScreen{live: strings.Contains(" "+strings.TrimSpace(string(cmdline))+" ", " boot=live ")}
	lastFrame := ""
	var nextRefresh time.Time
	for ctx.Err() == nil {
		if time.Now().After(nextRefresh) {
			screen.summary = readConsoleSummary(ctx)
			nextRefresh = time.Now().Add(10 * time.Second)
		}
		width, height := 80, 25
		if size, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ); err == nil && size.Col > 0 && size.Row > 0 {
			width, height = int(size.Col), int(size.Row)
		}
		frame := screen.render(width, height)
		if frame != lastFrame {
			if _, err := fmt.Fprint(os.Stdout, frame); err != nil {
				return err
			}
			lastFrame = frame
		}
		key, err := readConsoleKey(fd)
		if err != nil {
			return err
		}
		if screen.handleKey(ctx, key, height) {
			nextRefresh = time.Time{}
		}
	}
	return nil
}

func readConsoleKey(fd int) (byte, error) {
	read := func(wait int) (byte, error) {
		poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(poll, wait)
		if errors.Is(err, unix.EINTR) || n == 0 {
			return 0, nil
		}
		if err != nil {
			return 0, err
		}
		if poll[0].Revents&unix.POLLIN == 0 {
			return 0, errors.New("BBHyper console terminal disconnected")
		}
		var input [1]byte
		count, err := unix.Read(fd, input[:])
		if err != nil {
			return 0, err
		}
		if count == 0 {
			return 0, io.EOF
		}
		return input[0], nil
	}
	key, err := read(1000)
	if err != nil || key != '\x1b' {
		return key, err
	}
	prefix, err := read(35)
	if err != nil || (prefix != '[' && prefix != 'O') {
		return '\x1b', err
	}
	direction, err := read(35)
	switch direction {
	case 'A':
		return consoleUp, err
	case 'B':
		return consoleDown, err
	default:
		return 0, err
	}
}
