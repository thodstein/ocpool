package proxy

import (
	"testing"
	"time"
)

// Реальное тело 429 Google AI Studio API (OpenAI-совместимый эндпоинт):
// RPM-лимит модели и точное время разблокировки.
const google429RPMBody = `[{"error":{"code":429,"message":"You exceeded your current quota, please check your plan and billing details.\n* Quota exceeded for metric: generativelanguage.googleapis.com/generate_content_free_tier_requests, limit: 15, model: gemini-3.5-flash-lite, description: Generate content requests per minute limit exceeded on Free Tier. See https://aistudio.google.com/docs/rate-limits.\n* Quota exceeded for metric: generativelanguage.googleapis.com/generate_content_free_tier_input_token_count, limit: 250000, model: gemini-3.5-flash-lite, description: Generate content input tokens per minute limit exceeded on Free Tier.\nPlease retry in 42.090547741s."}}]`

func TestParseRetryHint(t *testing.T) {
	want, err := time.ParseDuration("42.090547741s")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		body string
		want time.Duration
		ok   bool
	}{
		{"google 429 c хинтом", google429RPMBody, want, true},
		{"простой хинт", "Please retry in 17s.", 17 * time.Second, true},
		{"часы и минуты", "please retry in 1h2m3s", time.Hour + 2*time.Minute + 3*time.Second, true},
		{"без хинта", `{"error":{"message":"no hint here"}}`, 0, false},
		{"больше суток — не доверяем", "Please retry in 48h", 0, false},
		{"мусор вместо длительности", "Please retry in xyz", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseRetryHint([]byte(tc.body))
			if ok != tc.ok {
				t.Fatalf("ok=%v, ожидалось %v (got=%v)", ok, tc.ok, got)
			}
			if ok && got != tc.want {
				t.Fatalf("got=%v, ожидалось %v", got, tc.want)
			}
		})
	}
}

func TestParseRPMLimit(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
		ok   bool
	}{
		{"RPM-лимит из реального 429", google429RPMBody, 15, true},
		{
			name: "только токен-лимит — не RPM",
			body: `* Quota exceeded for metric: generativelanguage.googleapis.com/generate_content_free_tier_input_token_count, limit: 250000, model: gemini-x, description: Generate content input tokens per minute limit exceeded on Free Tier.`,
			want: 0, ok: false,
		},
		{
			name: "суточный лимит — не RPM",
			body: `* Quota exceeded for metric: generativelanguage.googleapis.com/generate_content_free_tier_requests, limit: 250, model: gemini-x, description: Generate content requests per day limit exceeded on Free Tier.`,
			want: 0, ok: false,
		},
		{
			name: "лимит 0 (модель недоступна на free tier) — не учим",
			body: `* Quota exceeded for metric: generativelanguage.googleapis.com/generate_content_free_tier_requests, limit: 0, model: gemini-4-neon, description: Generate content requests per minute limit exceeded on Free Tier.`,
			want: 0, ok: false,
		},
		{"чужое тело без метрик", `{"error":{"message":"too many requests"}}`, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseRPMLimit([]byte(tc.body))
			if ok != tc.ok {
				t.Fatalf("ok=%v, ожидалось %v (got=%d)", ok, tc.ok, got)
			}
			if ok && got != tc.want {
				t.Fatalf("got=%d, ожидалось %d", got, tc.want)
			}
		})
	}
}

func TestReserveModelSlot(t *testing.T) {
	t0 := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	// Нет лимита — окно не ведётся, ожидания нет.
	if w := reserveModelSlot(nil, t0); w != 0 {
		t.Fatalf("nil modelRate: %v", w)
	}
	if w := reserveModelSlot(&modelRate{limit: 0}, t0); w != 0 {
		t.Fatalf("limit=0: %v", w)
	}

	r := &modelRate{limit: 2}
	if w := reserveModelSlot(r, t0); w != 0 {
		t.Fatalf("слот 1 должен быть свободен: %v", w)
	}
	if w := reserveModelSlot(r, t0.Add(5*time.Second)); w != 0 {
		t.Fatalf("слот 2 должен быть свободен: %v", w)
	}
	// Окно заполнено: ждём освобождения первого слота (t0+60s).
	if w := reserveModelSlot(r, t0.Add(10*time.Second)); w != 50*time.Second {
		t.Fatalf("ожидалось ожидание 50s, получилось %v", w)
	}
	// Слот, занятый при ожидании, не добавился: len(r.times) остался 2.
	if len(r.times) != 2 {
		t.Fatalf("в окне должно остаться 2 слота, got %d", len(r.times))
	}
	// После выхода первого слота из окна — снова свободно.
	if w := reserveModelSlot(r, t0.Add(61*time.Second)); w != 0 {
		t.Fatalf("после окна слот должен быть свободен: %v", w)
	}
	// В окне теперь [t0+5s, t0+61s]: следующий запрос в t0+62s ждёт до t0+65s.
	if w := reserveModelSlot(r, t0.Add(62*time.Second)); w != 3*time.Second {
		t.Fatalf("ожидалось ожидание 3s, получилось %v", w)
	}
}
