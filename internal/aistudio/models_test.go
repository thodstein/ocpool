package aistudio

import (
	"encoding/json"
	"testing"
	"time"
)

func TestFilterChatModels(t *testing.T) {
	all := []ModelInfo{
		{ID: "gemini-4-neon", DisplayName: "Gemini Neon", Methods: []string{"generateContent", "countTokens"}},
		{ID: "gemini-4-hydrogen", DisplayName: "Gemini Hydrogen", Methods: []string{"generateContent"}},
		{ID: "gemini-3.1-flash-image", DisplayName: "Nano Banana 2", Methods: []string{"generateContent"}},
		{ID: "gemini-3.8-flash-tts", DisplayName: "TTS", Methods: []string{"generateContent"}},
		{ID: "gemini-4-live", DisplayName: "Live", Methods: []string{"bidiGenerateContent"}},
		{ID: "gemini-decision-1", DisplayName: "Decision", Methods: []string{"createDecision"}},
		{ID: "deep-research-preview-04-2026", DisplayName: "DR", Methods: []string{"generateContent"}},
		{ID: "gemini-3.6-flash", DisplayName: "Gemini 3.6 Flash", Methods: []string{"generateContent"}},
		{ID: "gemma-4-31b-it", DisplayName: "Gemma 4 31B", Methods: []string{"generateContent"}},
		{ID: "lyria-4", DisplayName: "Lyria 4", Methods: []string{"generateContent"}},
	}
	got := FilterChatModels(all)
	ids := make([]string, 0, len(got))
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	want := []string{"gemini-3.6-flash", "gemini-4-hydrogen", "gemini-4-neon", "gemma-4-31b-it"}
	if len(ids) != len(want) {
		t.Fatalf("ids=%v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("ids=%v, want %v", ids, want)
		}
	}
}

func TestModelMapAndSaved(t *testing.T) {
	saved := ToSavedModels([]ModelInfo{{ID: "gemini-4-neon", DisplayName: "Gemini Neon"}, {ID: "x"}})
	if len(saved) != 2 || saved[1].DisplayName != "x" {
		t.Fatalf("saved=%+v", saved)
	}
	mm := ModelMap(saved)
	if mm["gemini-4-neon"] != "gemini-4-neon" || len(mm) != 2 {
		t.Fatalf("model map=%v", mm)
	}
}

func TestContentText(t *testing.T) {
	if got := ContentText(json.RawMessage(`"привет"`)); got != "привет" {
		t.Fatalf("string content: %q", got)
	}
	parts := `[{"type":"text","text":"a"},{"type":"image_url","image_url":{"url":"x"}},{"type":"text","text":"b"}]`
	if got := ContentText(json.RawMessage(parts)); got != "a\nb" {
		t.Fatalf("parts content: %q", got)
	}
	if got := ContentText(json.RawMessage(`null`)); got != "" {
		t.Fatalf("null content: %q", got)
	}
}

func TestBuildPrompt(t *testing.T) {
	single := []ChatMessage{{Role: "user", Content: json.RawMessage(`"Reply TIGER"`)}}
	if got := BuildPrompt(single); got != "Reply TIGER" {
		t.Fatalf("single: %q", got)
	}
	multi := []ChatMessage{
		{Role: "system", Content: json.RawMessage(`"Be brief"`)},
		{Role: "user", Content: json.RawMessage(`"hi"`)},
		{Role: "assistant", Content: json.RawMessage(`"hello"`)},
		{Role: "user", Content: json.RawMessage(`"how are you"`)},
	}
	want := "System instructions:\nBe brief\n\nUser: hi\n\nAssistant: hello\n\nUser: how are you"
	if got := BuildPrompt(multi); got != want {
		t.Fatalf("multi:\n%q\nwant:\n%q", got, want)
	}
}

func TestSapisidAuthFormat(t *testing.T) {
	cookie := "SAPISID=sapi; __Secure-1PAPISID=sapi1; __Secure-3PAPISID=sapi3; SID=s"
	ts := time.Unix(1700000000, 0)
	got := sapisidAuth(cookie, ts)
	want := "SAPISIDHASH 1700000000_d4364cc234b1aaf45aa9f0809722ebe552f2f163 " +
		"SAPISID1PHASH 1700000000_5f4a2570a6165f00dd86fb999247b9a2bd8ce6ed " +
		"SAPISID3PHASH 1700000000_d9b2fe830a312052628187d5c71d973708ade7ea"
	if got != want {
		t.Fatalf("sapisidAuth:\n got %q\nwant %q", got, want)
	}
	if got := sapisidAuth("SID=only", ts); got != "" {
		t.Fatalf("без SAPISID ожидалась пустая подпись, got %q", got)
	}
}
