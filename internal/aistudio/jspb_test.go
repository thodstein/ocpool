package aistudio

import (
	"strings"
	"testing"
)

const genRespFixture = `[[[[[[[[null,"4"]],"model"]]],null,[222,2,256,null,[[1,222]],null,[[1,2]],null,null,32],null,null,null,null,"v1_abc"],[[[[[[null,"",null,null,null,null,null,null,null,null,null,null,null,null,"Et0C"]],"model"],1]],null,[222,2,256,null,[[1,222]],null,[[1,2]],null,null,32],null,null,null,null,"v1_abc"]]]`

func TestExtractGenerateTextBasic(t *testing.T) {
	got, err := ExtractGenerateText([]byte(genRespFixture))
	if err != nil {
		t.Fatalf("ExtractGenerateText: %v", err)
	}
	if got != "4" {
		t.Fatalf("got %q, want %q", got, "4")
	}
}

func TestExtractGenerateTextMultipleParts(t *testing.T) {
	body := `[[[[[[[null,"Hello "],[null,"world"]],"model"]]]]]`
	got, err := ExtractGenerateText([]byte(body))
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got != "Hello world" {
		t.Fatalf("got %q", got)
	}
}

func TestExtractGenerateTextSkipsThoughts(t *testing.T) {
	// Часть-размышление: флаг thought (индекс 12 = 1) — в ответ попасть не должна.
	thought := `[null,"**Analyzing** internal reasoning",null,null,null,null,null,null,null,null,null,null,1]`
	body := `[[[[[[` + thought + `,[null,"hel"],[null,"lo"]],"model"]]]]]`
	got, err := ExtractGenerateText([]byte(body))
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if got != "hello" {
		t.Fatalf("got %q, want %q (thought-часть не должна попадать в ответ)", got, "hello")
	}
}

func TestExtractGenerateTextEmptyAndBroken(t *testing.T) {
	if got, err := ExtractGenerateText([]byte(`[null,null]`)); err != nil || got != "" {
		t.Fatalf("пустой ответ: got %q err %v", got, err)
	}
	if _, err := ExtractGenerateText([]byte(`not-json`)); err == nil {
		t.Fatal("ожидалась ошибка парсинга")
	}
}

func TestExtractRPCError(t *testing.T) {
	code, msg := ExtractRPCError([]byte(`[,[7,"The caller does not have permission"]]`))
	if code != 7 || msg != "The caller does not have permission" {
		t.Fatalf("code=%d msg=%q", code, msg)
	}
	code, msg = ExtractRPCError([]byte(`[8,"You have reached your rate limit",[[1,2]]]`))
	if code != 8 || !strings.Contains(msg, "rate limit") {
		t.Fatalf("code=%d msg=%q", code, msg)
	}
	if c, m := ExtractRPCError([]byte(`[null,"ok"]`)); c != 0 || m != "" {
		t.Fatalf("ложное срабатывание: %d %q", c, m)
	}
}

func TestParseListModels(t *testing.T) {
	body := `[[["models/gemini-4-neon",null,"0.1","Gemini Neon","desc",1000,100,["generateContent","countTokens"],null],["models/gemini-3.1-flash-image",null,"0.1","Nano Banana 2","img",1000,100,["generateContent"],null]]]`
	models, err := ParseListModels([]byte(body))
	if err != nil {
		t.Fatalf("ParseListModels: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("len=%d", len(models))
	}
	if models[0].ID != "gemini-4-neon" || models[0].DisplayName != "Gemini Neon" {
		t.Fatalf("model[0]=%+v", models[0])
	}
	if len(models[0].Methods) != 2 || models[0].Methods[0] != "generateContent" {
		t.Fatalf("methods=%v", models[0].Methods)
	}
	if _, err := ParseListModels([]byte(`[null]`)); err == nil {
		t.Fatal("пустой список должен давать ошибку")
	}
}
