package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

	"yardr-tg/internal/config"
	"yardr-tg/internal/tg"
)

func readTokenLine(raw io.Reader, br *bufio.Reader, out io.Writer, suppressEcho func(*os.File) (func(), bool, error)) (string, error) {
	restore := func() {}
	echoDisabled := false
	if f, ok := raw.(*os.File); ok {
		var err error
		restore, echoDisabled, err = suppressEcho(f)
		if err != nil {
			return "", err
		}
	}
	defer restore()
	fmt.Fprint(out, "Step 1/4 — BotFather token (input hidden): ")
	line, err := br.ReadString('\n')
	if echoDisabled {
		fmt.Fprintln(out)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return "", errors.New("init: failed to read bot token")
	}
	token := strings.TrimSpace(line)
	if token == "" || strings.ContainsFunc(token, unicode.IsSpace) || strings.ContainsFunc(token, unicode.IsControl) {
		return "", errors.New("init: bot token is empty or malformed")
	}
	return token, nil
}

func readYesNo(br *bufio.Reader) bool {
	line, _ := br.ReadString('\n')
	ans := strings.ToLower(strings.TrimSpace(line))
	return ans == "y" || ans == "yes"
}

func drainPendingUpdates(ctx context.Context, bot *tg.Client) (int64, error) {
	drainCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	updates, err := bot.GetUpdates(drainCtx, tg.GetUpdatesParams{
		Offset:         -1,
		Limit:          100,
		Timeout:        0,
		AllowedUpdates: []string{"message"},
	})
	if err != nil {
		if errors.Is(err, tg.ErrConflict409) {
			return 0, err
		}
		var apiErr *tg.APIError
		if errors.As(err, &apiErr) {
			return 0, fmt.Errorf("init: telegram getUpdates failed: %w", err)
		}
		if ctx.Err() != nil {
			return 0, errors.New("init: cancelled while preparing Telegram pairing")
		}
		return 0, nil
	}
	var offset int64
	for _, u := range updates {
		if u.UpdateID >= offset {
			offset = u.UpdateID + 1
		}
	}
	return offset, nil
}

func matchesPairCode(text, botUsername, code string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || code == "" {
		return false
	}
	if config.EqualSecret(trimmed, code) {
		return true
	}
	cmd, arg, ok := strings.Cut(trimmed, " ")
	if !ok {
		return false
	}
	cmdLower := strings.ToLower(cmd)
	if cmdLower != "/start" && cmdLower != "/start@"+strings.ToLower(botUsername) {
		return false
	}
	return config.EqualSecret(strings.TrimSpace(arg), code)
}

func pairPrivateChat(ctx context.Context, bot *tg.Client, botUsername, yard, code string, offset, startedAt int64, errs io.Writer, pairTimeout time.Duration, pollTimeout int) (int64, int64, error) {
	if pairTimeout <= 0 {
		pairTimeout = defaultPairTimeout
	}
	if pollTimeout < 0 {
		pollTimeout = 0
	}
	pairCtx, cancel := context.WithTimeout(ctx, pairTimeout)
	defer cancel()

	for pairCtx.Err() == nil {
		waitSec := pollTimeout
		if dl, ok := pairCtx.Deadline(); ok {
			rem := int(time.Until(dl).Seconds())
			if rem < waitSec {
				waitSec = max(rem, 0)
			}
		}
		updates, err := bot.GetUpdates(pairCtx, tg.GetUpdatesParams{
			Offset:         offset,
			Limit:          100,
			Timeout:        waitSec,
			AllowedUpdates: []string{"message"},
		})
		if err != nil {
			if errors.Is(err, tg.ErrConflict409) {
				return 0, -1, err
			}
			var apiErr *tg.APIError
			if errors.As(err, &apiErr) {
				return 0, -1, fmt.Errorf("init: telegram getUpdates failed: %w", err)
			}
			if pairCtx.Err() != nil {
				break
			}
			delay := time.Second
			var rl *tg.RateLimitError
			if errors.As(err, &rl) && rl.RetryAfter > 0 {
				delay = rl.RetryAfter
			}
			t := time.NewTimer(delay)
			select {
			case <-pairCtx.Done():
				t.Stop()
			case <-t.C:
			}
			continue
		}
		for _, u := range updates {
			if u.UpdateID >= offset {
				offset = u.UpdateID + 1
			}
			if u.DecodeErr != nil || u.Message == nil {
				continue
			}
			m := u.Message
			if m.Chat.Type != "private" || m.From == nil || m.From.IsBot || m.From.ID < 1 || m.Chat.ID != m.From.ID {
				continue
			}
			if m.Date <= 0 || m.Date < startedAt-60 {
				continue
			}
			if !matchesPairCode(m.Text, botUsername, code) {
				continue
			}
			sendCtx, cancelSend := context.WithTimeout(ctx, 15*time.Second)
			_, sendErr := bot.SendMessage(sendCtx, tg.SendMessageParams{
				ChatID: m.Chat.ID,
				Text:   fmt.Sprintf("Paired with yardr-tg (%s). Finish setup in your terminal.", yard),
			})
			cancelSend()
			if sendErr != nil {
				fmt.Fprintf(errs, "yardr-tg: init: paired, but confirmation message failed: %v\n", sendErr)
			}
			return m.From.ID, u.UpdateID, nil
		}
	}
	if ctx.Err() != nil {
		return 0, -1, errors.New("init: cancelled while waiting for Telegram pairing")
	}
	return 0, -1, errors.New("init: timed out waiting for a private Telegram message with the pairing code (retry or pass --user-id)")
}
