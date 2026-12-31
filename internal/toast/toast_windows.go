//go:build windows

// Package toast показывает нативные Windows Toast-уведомления без внешних
// зависимостей: формирует XML и отправляет его через встроенный PowerShell
// (Windows.UI.Notifications), не создавая консольного окна.
package toast

import (
	"encoding/base64"
	"os/exec"
	"strings"
	"syscall"
	"unicode/utf16"
)

// appID — AUMID встроенного PowerShell, от имени которого показывается тост
// (не требует регистрации приложения в меню «Пуск»).
const appID = `{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe`

// Show отображает Toast с заголовком title и текстом msg. Не блокирует вызывающего.
func Show(title, msg string) error {
	script := buildScript(title, msg)
	encoded := encodeUTF16LE(script)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-EncodedCommand", encoded)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func buildScript(title, msg string) string {
	xml := `<toast><visual><binding template="ToastGeneric"><text>` + xmlEscape(title) +
		`</text><text>` + xmlEscape(msg) + `</text></binding></visual></toast>`
	return strings.Join([]string{
		`$ErrorActionPreference = 'SilentlyContinue'`,
		`[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null`,
		`[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null`,
		`$xml = New-Object Windows.Data.Xml.Dom.XmlDocument`,
		`$xml.LoadXml('` + strings.ReplaceAll(xml, `'`, `''`) + `')`,
		`$toast = [Windows.UI.Notifications.ToastNotification]::new($xml)`,
		`[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('` + strings.ReplaceAll(appID, `'`, `''`) + `').Show($toast)`,
	}, "\n")
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

func encodeUTF16LE(s string) string {
	u := utf16.Encode([]rune(s))
	buf := make([]byte, 0, len(u)*2)
	for _, c := range u {
		buf = append(buf, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(buf)
}
