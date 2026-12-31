package aistudio

import (
	"strings"
	"testing"
)

func TestParseCookieInputCurl(t *testing.T) {
	curl := `curl 'https://alkalimakersuite-pa.clients6.google.com/$rpc/x/ListModels' \
  -H 'accept: */*' \
  -H 'cookie: NID=abc; HSID=def; SSID=ghi; SAPISID=sapi; __Secure-1PSID=p1; SID=sid' \
  --data-raw '[]'`
	got, err := ParseCookieInput(curl)
	if err != nil {
		t.Fatalf("ParseCookieInput: %v", err)
	}
	if !strings.Contains(got, "SAPISID=sapi") || !strings.Contains(got, "HSID=def") {
		t.Fatalf("cookie потерял пары: %q", got)
	}
	// порядок сохраняется как во вводе
	if strings.Index(got, "NID=abc") > strings.Index(got, "SAPISID=sapi") {
		t.Fatalf("порядок пар cookie нарушен: %q", got)
	}
}

func TestParseCookieInputHeaderAndRaw(t *testing.T) {
	hdr := "cookie: SAPISID=x; SID=y; HSID=z\n"
	got, err := ParseCookieInput(hdr)
	if err != nil {
		t.Fatalf("header: %v", err)
	}
	if got != "SAPISID=x; SID=y; HSID=z" {
		t.Fatalf("got %q", got)
	}
	raw := " SAPISID=a ; SID=b ;; "
	got, err = ParseCookieInput(raw)
	if err != nil {
		t.Fatalf("raw: %v", err)
	}
	if got != "SAPISID=a; SID=b" {
		t.Fatalf("raw normalise: %q", got)
	}
}

func TestParseCookieInputRejectsGarbage(t *testing.T) {
	for _, in := range []string{"", "   ", "просто текст без cookie", `{"input":"x"}`} {
		if _, err := ParseCookieInput(in); err == nil {
			t.Fatalf("ожидалась ошибка для %q", in)
		}
	}
}

func TestValidateAIStudioCookie(t *testing.T) {
	if err := ValidateAIStudioCookie("SAPISID=1; SID=2"); err != nil {
		t.Fatalf("валидная строка отклонена: %v", err)
	}
	if err := ValidateAIStudioCookie("SID=2; HSID=3"); err == nil {
		t.Fatal("без SAPISID должно быть ошибкой")
	}
	if err := ValidateAIStudioCookie("SAPISID=1"); err == nil {
		t.Fatal("без сессионных cookies должно быть ошибкой")
	}
}

func TestCookieNamesSortedNoValues(t *testing.T) {
	names := CookieNames("SAPISID=secret; HSID=h; NID=n")
	want := []string{"HSID", "NID", "SAPISID"}
	if len(names) != len(want) {
		t.Fatalf("names=%v", names)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("names=%v, want %v", names, want)
		}
	}
	for _, n := range names {
		if strings.Contains(n, "secret") || strings.Contains(n, "=") {
			t.Fatalf("в имена попали значения: %v", names)
		}
	}
}

func TestCookieValue(t *testing.T) {
	c := "A=1; SAPISID=xyz; B=2"
	if got := cookieValue(c, "SAPISID"); got != "xyz" {
		t.Fatalf("cookieValue=%q", got)
	}
	if got := cookieValue(c, "missing"); got != "" {
		t.Fatalf("missing=%q", got)
	}
}
