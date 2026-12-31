//go:build windows

package tray

import (
	"fmt"
	"image/color"
	"sync"
	"time"

	"fyne.io/systray"
)

var (
	iconGreen  = GenerateICO(color.RGBA{R: 34, G: 197, B: 94, A: 255}, 32)
	iconYellow = GenerateICO(color.RGBA{R: 250, G: 204, B: 21, A: 255}, 32)
	iconRed    = GenerateICO(color.RGBA{R: 239, G: 68, B: 68, A: 255}, 32)
	iconGray   = GenerateICO(color.RGBA{R: 148, G: 163, B: 184, A: 255}, 32)

	quitOnce sync.Once
)

// Run запускает цикл трея и блокирует вызывающую горутину до выхода.
// Должен вызываться из главной горутины (требование systray на Windows).
func Run(actions Actions) {
	systray.Run(func() { onReady(actions) }, func() {
		if actions.Quit != nil {
			actions.Quit()
		}
	})
}

// Quit завершает цикл трея.
func Quit() {
	quitOnce.Do(func() { systray.Quit() })
}

func onReady(actions Actions) {
	systray.SetIcon(iconGray)
	systray.SetTitle("OCPool")
	systray.SetTooltip("OCPool — запуск…")

	statusItem := systray.AddMenuItem("OCPool", "Статус OCPool")
	statusItem.Disable()
	openItem := systray.AddMenuItem("Открыть OCPool", "Открыть веб-интерфейс в браузере")
	systray.AddSeparator()

	strategyParent := systray.AddMenuItem("Стратегия ротации", "Переключить стратегию без перезапуска")
	strategyItems := map[string]*systray.MenuItem{}
	for _, st := range Strategies {
		opt := st
		item := strategyParent.AddSubMenuItem(opt.Label, "Стратегия "+opt.ID)
		strategyItems[opt.ID] = item
		go func() {
			for range item.ClickedCh {
				if actions.SwitchStrategy != nil {
					actions.SwitchStrategy(opt.ID)
				}
			}
		}()
	}
	systray.AddSeparator()

	checkUpdateItem := systray.AddMenuItem("Проверить обновления", "Проверить GitHub Releases")
	updateNowItem := systray.AddMenuItem("Обновить сейчас (1 клик)", "Скачать, проверить SHA256 и обновить")
	autostartItem := systray.AddMenuItemCheckbox("Автозапуск при входе в Windows", "HKCU\\...\\Run", false)
	systray.AddSeparator()
	quitItem := systray.AddMenuItem("Выход", "Остановить OCPool")

	go func() {
		for range openItem.ClickedCh {
			if actions.OpenUI != nil {
				actions.OpenUI()
			}
		}
	}()
	go func() {
		for range checkUpdateItem.ClickedCh {
			if actions.CheckUpdate != nil {
				actions.CheckUpdate()
			}
		}
	}()
	go func() {
		for range updateNowItem.ClickedCh {
			if actions.UpdateNow != nil {
				actions.UpdateNow()
			}
		}
	}()
	go func() {
		for range autostartItem.ClickedCh {
			if actions.SetAutostart == nil {
				continue
			}
			current := false
			if actions.AutostartEnabled != nil {
				current = actions.AutostartEnabled()
			}
			if current {
				_ = actions.SetAutostart(false)
				autostartItem.Uncheck()
			} else {
				_ = actions.SetAutostart(true)
				autostartItem.Check()
			}
		}
	}()
	go func() {
		<-quitItem.ClickedCh
		Quit()
	}()

	// Периодическое обновление статуса.
	go func() {
		refresh := func() {
			if actions.Status == nil {
				return
			}
			st := actions.Status()
			icon := iconGray
			state := "нет ключей"
			switch {
			case st.TotalKeys == 0:
				icon = iconGray
				state = "нет ключей"
			case st.LiveKeys == 0:
				icon = iconRed
				state = "все ключи недоступны"
			case st.LiveKeys >= st.TotalKeys && st.Healthy:
				icon = iconGreen
				state = "работает"
			case st.LiveKeys > 0:
				icon = iconYellow
				state = "частично доступно"
			default:
				icon = iconRed
			}
			systray.SetIcon(icon)
			systray.SetTooltip(fmt.Sprintf("OCPool %s — %s · ключей %d/%d · RPM %d",
				st.Version, state, st.LiveKeys, st.TotalKeys, st.RPM))
			statusItem.SetTitle(fmt.Sprintf("Ключи: %d/%d · RPM: %d", st.LiveKeys, st.TotalKeys, st.RPM))
			for id, item := range strategyItems {
				if id == st.Strategy {
					item.Check()
				} else {
					item.Uncheck()
				}
			}
			if actions.AutostartEnabled != nil {
				if actions.AutostartEnabled() {
					autostartItem.Check()
				} else {
					autostartItem.Uncheck()
				}
			}
		}
		refresh()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			refresh()
		}
	}()
}
