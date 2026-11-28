package telegram

import (
	"strings"
	"testing"

	"github.com/tkcrm/mx/logger"
	"gopkg.in/telebot.v3"

	"github.com/sxwebdev/downloaderbot/internal/config"
	"github.com/sxwebdev/downloaderbot/internal/limiter"
	"github.com/sxwebdev/downloaderbot/internal/services/parser"
)

func TestOnText_LinkRejections(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		text    string
		want    string
		notWant string
	}{
		{"supported provider not enabled", "look https://rt.pornhub.com/view_video.php?viewkey=6acaf92c28373", "⚠️ provider pornhub is disabled", "ERROR"},
		{"unknown site", "https://example.com/video/1", "⚠️ this link is not supported", "ERROR"},
		{"youtube not enabled", "https://youtube.com/shorts/HTggDO9KFFo", "⚠️ provider youtube is disabled", "ERROR"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			api := &fakeBotAPI{}
			h, _ := newDeliveryHandler(t, api, &sizedLoader{})

			ps, err := parser.New(logger.Default(), &config.Config{EnabledProviders: []string{"instagram", "tiktok", "twitter"}})
			if err != nil {
				t.Fatalf("parser.New: %v", err)
			}
			lim, err := limiter.New("10-M")
			if err != nil {
				t.Fatal(err)
			}
			h.parserService, h.lim = ps, lim

			c := h.bot.NewContext(telebot.Update{Message: &telebot.Message{
				ID: 7, Text: tc.text, Chat: &telebot.Chat{ID: 42, Type: telebot.ChatPrivate},
			}})
			if err := h.OnText(c); err != nil {
				t.Fatalf("OnText: %v", err)
			}

			calls := api.mediaCalls()
			if len(calls) != 1 || calls[0].method != "sendMessage" {
				t.Fatalf("calls = %+v, want one reply", calls)
			}
			f := calls[0].fields
			if f["text"] != tc.want || strings.Contains(f["text"], tc.notWant) || f["parse_mode"] != "" {
				t.Errorf("reply = %q (parse_mode %q), want %q as plain text", f["text"], f["parse_mode"], tc.want)
			}
			if !strings.Contains(f["reply_parameters"]+f["reply_to_message_id"], "7") {
				t.Errorf("fields = %v, want a reply to the user's message", f)
			}
		})
	}
}

// Rejected links are answered without charging the rate limit.
func TestOnText_RejectionsSkipTheLimit(t *testing.T) {
	t.Parallel()
	api := &fakeBotAPI{}
	h, _ := newDeliveryHandler(t, api, &sizedLoader{})
	ps, err := parser.New(logger.Default(), &config.Config{EnabledProviders: []string{"instagram"}})
	if err != nil {
		t.Fatal(err)
	}
	lim, err := limiter.New("1-M")
	if err != nil {
		t.Fatal(err)
	}
	h.parserService, h.lim = ps, lim

	for range 3 {
		c := h.bot.NewContext(telebot.Update{Message: &telebot.Message{
			ID: 7, Text: "https://youtube.com/shorts/HTggDO9KFFo", Chat: &telebot.Chat{ID: 42, Type: telebot.ChatPrivate},
		}})
		if err := h.OnText(c); err != nil {
			t.Fatalf("OnText: %v", err)
		}
	}
	for _, call := range api.mediaCalls() {
		if strings.Contains(call.fields["text"], "limits") {
			t.Fatalf("reply = %q, want only rejections", call.fields["text"])
		}
	}
	if err := h.checkLimit(t.Context(), 42); err != nil {
		t.Errorf("limit spent by rejected links: %v", err)
	}
}

func TestOnQuery_LinkRejection(t *testing.T) {
	t.Parallel()
	api := &fakeBotAPI{}
	h, _ := newDeliveryHandler(t, api, &sizedLoader{})
	ps, err := parser.New(logger.Default(), &config.Config{EnabledProviders: []string{"instagram"}})
	if err != nil {
		t.Fatal(err)
	}
	lim, err := limiter.New("10-M")
	if err != nil {
		t.Fatal(err)
	}
	h.parserService, h.lim = ps, lim

	c := h.bot.NewContext(telebot.Update{Query: &telebot.Query{
		ID: "q1", Text: "https://rt.pornhub.com/view_video.php?viewkey=6acaf92c28373", Sender: &telebot.User{ID: 42},
	}})
	if err := h.OnQuery(c); err != nil {
		t.Fatalf("OnQuery: %v", err)
	}

	var answer *apiCall
	for _, call := range api.mediaCalls() {
		if call.method == "answerInlineQuery" {
			answer = &call
		}
	}
	if answer == nil {
		t.Fatalf("calls = %+v, want an inline answer", api.mediaCalls())
	}
	results := answer.fields["results"]
	if !strings.Contains(results, `"title":"Not available"`) || !strings.Contains(results, "provider pornhub is disabled") {
		t.Errorf("results = %s, want the rejection under its own title", results)
	}
}
