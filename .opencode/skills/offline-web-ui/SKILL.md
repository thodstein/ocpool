---
name: offline-web-ui
description: "Правила встроенного 100% оффлайн Web UI OCPool на HTML + локальном Tailwind + Alpine.js 3 через embed.FS: никаких CDN/внешних URL, тёмная тема, SSE-логи, CSRF, i18n ru/en, доступность, адаптив, состояния загрузки/пустоты/ошибки, структура мастера и дашборда. Применять при создании web/, internal/web (embed), internal/api и любых изменениях фронтенда."
---

# offline-web-ui — встроенный оффлайн-интерфейс

Навык обязателен для `web/`, embed-пакета и `internal/api` (раздача статики, SSE, CSRF). Интерфейс
открывается на `http://127.0.0.1:18080` (фактический порт — `data/runtime.json`) и обязан работать
полностью оффлайн на чистой Windows без Node.js, npm, Python и интернета.

## 1. Жёсткие оффлайн-правила (P0)

1. **Ни одного внешнего URL в рантайме.** Запрещены `https://cdn...`, `unpkg`, `jsdelivr`,
   `googleapis`, `fonts.gstatic`, любые `<link href="http...">`, `<script src="http...">`,
   `@import url(http...)`, `url(http...)` в CSS, внешние шрифты и картинки.
2. Всё — CSS, JS, шрифты (если вообще нужны), иконки, изображения — лежит в `web/` и `web/vendor/`
   и вшивается в бинарник через `embed.FS`.
3. **Иконки — только inline SVG** (спрайт в `index.html` или Alpine-компонент); никаких иконочных
   веб-шрифтов и CDN-иконок.
4. **Шрифты — системный стек**, без `@font-face` на внешний источник. Моноширинный стек для логов/JSON.
5. Никаких runtime-сборок фронтенда: никакого `npm install`/`vite`/`webpack` в процессе работы
   приложения и в обязательном пути сборки Go. Tailwind поставляется **скомпилированным CSS**
   (либо вендорным standalone-бинарником CLI только для разработки; результат компиляции коммитится).
6. Внешние ссылки на документацию/репозиторий допустимы только как явные ссылки, открывающиеся в новой
   вкладке по клику; они не должны загружаться автоматически (никаких префетчей/шрифтов/аналитики).

Системные стеки:

```css
:root {
  --font-sans:
    system-ui, -apple-system, "Segoe UI", Roboto, "Helvetica Neue", Arial,
    sans-serif;
  --font-mono:
    ui-monospace, "Cascadia Mono", "Cascadia Code", Consolas, "Courier New",
    monospace;
}
```

## 2. Расположение файлов и embed.FS

Go не умеет `//go:embed ../../web` (путь не может выходить за родителя пакета). Поэтому embed-пакет
лежит в самом `web/` (ТЗ-каталог фронтенда), а HTTP-слой в `internal/web`/`internal/api` импортирует
`ocpool/web`. Каноническая структура:

```text
web/
  embed.go                 # package webassets; //go:embed ... ; экспорт FS()
  index.html               # единственная страница (Alpine, переключение разделов)
  assets/
    theme-init.js          # крошечный скрипт темы в <head> (до отрисовки)
    api.js                 # fetch-обёртка, CSRF-заголовок, обработка 401/ошибок
    app.js                 # корневой Alpine-компонент, роутер разделов, i18n
    dashboard.js
    accounts.js
    proxies.js
    opencode.js
    logs.js
    settings.js
    styles.css             # кастомные CSS-переменные/компоненты поверх Tailwind
    i18n/
      ru.js                # словарь по умолчанию
      en.js
  vendor/
    alpinejs/alpine.min.js # Alpine.js 3.x, скачанный и закоммиченный
    tailwind/tailwind.css  # СКОМПИЛИРОВАННЫЙ Tailwind (не CDN-скрипт!)
  img/
    logo.svg
    empty-state.svg
```

`web/embed.go`:

```go
// Package webassets вшивает весь оффлайн-фронтенд OCPool в бинарник.
package webassets

import (
	"embed"
	"io/fs"
)

// Встроены только локальные файлы. Новые каталоги обязательно добавлять сюда.
//
//go:embed all:vendor all:assets all:img index.html
var content embed.FS

// FS возвращает файловую систему с корнем в каталоге web/.
func FS() fs.FS {
	sub, err := fs.Sub(content, ".")
	if err != nil {
		panic(err) // невозможно для валидного embed
	}
	return sub
}
```

Раздача в `internal/web` (Go 1.22+ pattern-mux; в проекте Go 1.27):

```go
func Register(mux *http.ServeMux) {
	staticFS := http.FS(webassets.FS())
	fileServer := http.FileServerFS(webassets.FS())

	mux.Handle("GET /vendor/", fileServer)
	mux.Handle("GET /assets/", fileServer)
	mux.Handle("GET /img/", fileServer)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		// Не отдаём произвольные пути как файлы: для неизвестных непохожих на файл
		// маршрутов возвращаем index.html (клиентские разделы), для отсутствующих
		// статических файлов — 404.
		if r.URL.Path != "/" && strings.Contains(filepath.Base(r.URL.Path), ".") {
			if _, err := fs.Stat(webassets.FS(), strings.TrimPrefix(r.URL.Path, "/")); err != nil {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache") // index.html всегда свежий
		http.ServeFileFS(w, r, webassets.FS(), "index.html")
	})
	_ = staticFS
}
```

Заголовки кэширования: для `/vendor/*` и `/assets/*` с хешами в имени можно `max-age=31536000, immutable`;
для `index.html` — `no-cache`. Без хешей в именах не ставить долгий кэш на `app.js/styles.css`.

## 3. Стек: Tailwind + Alpine без Node в рантайме

### 3.1 Tailwind

- Запрещён `<script src="https://cdn.tailwindcss.com">` — это внешний запрос и runtime-компилятор.
- В репозитории лежит скомпилированный `web/vendor/tailwind/tailwind.css`.
- Для разработки допустим standalone-кли: `tailwindcss.exe -i web/assets/tailwind.input.css -o web/vendor/tailwind/tailwind.css --minify`,
  но сборка OCPool (`go build`) **не должна** вызывать Node/Tailwind: CSS уже закоммичен. После изменения
  классов разработчик пересобирает CSS и коммитит результат.
- Дизайн-токены (цвета, поверхности, бордеры, радиусы, тени) объявляются CSS-переменными в `styles.css`
  и маппятся в Tailwind-конфиг на этапе компиляции; не размазывать хардкод-цвета по разметке.

### 3.2 Alpine.js

- Только локальный `web/vendor/alpinejs/alpine.min.js` версии 3.x, подключение обычным `<script defer src="/vendor/alpinejs/alpine.min.js">`.
- Компоненты — через `document.addEventListener('alpine:init', ...)` и `Alpine.data(...)` в отдельных
  файлах разделов; не писать всю логику инлайн в HTML.
- Состояние разделов и загрузки — в Alpine-сторе; никаких глобальных переменных поверх `window` кроме
  явно задокументированных (`OCPool`).
- Alpine стандартной сборки использует `new Function` для выражений — это требует `'unsafe-eval'` в CSP
  (раздел 4). Если требуется строгий CSP без eval, используется CSP-сборка Alpine и выражения только
  через методы компонентов; не смешивать два варианта.

## 4. Безопасность: CSP, CSRF, секреты

### 4.1 Content-Security-Policy (заголовок на все ответы UI)

Рекомендуемый CSP для локального UI с обычным Alpine:

```text
default-src 'self';
script-src 'self' 'unsafe-eval';
style-src 'self' 'unsafe-inline';
img-src 'self' data:;
font-src 'self' data:;
connect-src 'self';
media-src 'self';
object-src 'none';
base-uri 'self';
frame-ancestors 'none';
form-action 'self'
```

- `connect-src 'self'` разрешает и SSE (`/api/v1/logs/stream`), и fetch, и WS только на тот же origin.
- Если используется CSP-сборка Alpine — убрать `'unsafe-eval'`. `'unsafe-inline'` в `style-src` нужен для
  динамических стилей Alpine/прогресс-баров; инлайн-скрипты не использовать (кроме крошечного
  theme-init, который вынесен в файл — это позволяет оставить `script-src 'self'`).
- Дополнительные заголовки: `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`,
  `X-Frame-Options: DENY` (или CSP `frame-ancestors 'none'`).

### 4.2 CSRF для Admin API

Data plane (`/pool/...`, `/v1/...`) аутентифицируется `local_proxy_token` и вызывается OpenCode, а не
браузером — CSRF на него не навешивается. CSRF-мидлвар применяется к небезопасным методам
(`POST/PUT/PATCH/DELETE`) `/api/v1/...`:

1. Обязателен пользовательский заголовок `X-OCPool-Request: 1` (кросс-доменный простой запрос не может
   его поставить без CORS-preflight, а сервер не отдаёт разрешающий CORS).
2. `Origin` (предпочтительно) либо `Referer` обязан быть того же loopback-origin: хост
   `127.0.0.1`/`localhost` и **фактический порт** сервера.
3. Если Origin/Referer отсутствуют (небраузерный клиент) — запрос к Admin API отклоняется, кроме
   явно разрешённых локальных сценариев с admin-токеном (если включён пароль).

```go
func CSRFMiddleware(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        switch r.Method {
        case http.MethodGet, http.MethodHead, http.MethodOptions:
            next.ServeHTTP(w, r)
            return
        }
        if !strings.HasPrefix(r.URL.Path, "/api/v1/") {
            next.ServeHTTP(w, r) // data plane защищён токеном
            return
        }
        if r.Header.Get("X-OCPool-Request") != "1" {
            http.Error(w, `{"error":"csrf: missing custom header"}`, http.StatusForbidden)
            return
        }
        origin := r.Header.Get("Origin")
        if origin == "" {
            if ref := r.Header.Get("Referer"); ref != "" {
                if u, err := url.Parse(ref); err == nil {
                    origin = u.Scheme + "://" + u.Host
                }
            }
        }
        if !isLoopbackSameOrigin(origin, r.Host) {
            http.Error(w, `{"error":"csrf: origin rejected"}`, http.StatusForbidden)
            return
        }
        next.ServeHTTP(w, r)
    })
}
```

Фронтовой `api.js` всегда добавляет `X-OCPool-Request: 1`, `Content-Type: application/json` и
`Accept: application/json`; для FormData `Content-Type` не выставляется вручную.

### 4.3 Секреты в UI

- Бэкенд отдаёт только `api_key_mask` (`****1234`) и `uri`-маску; сырой ключ/URI в JSON API не
  возвращается (кроме момента создания, если это необходимо для подтверждения, — но и тогда не
  сохранять его в Alpine-состоянии после закрытия модалки).
- В логах, SSE, ошибках, диагностическом ZIP — только маски (`crypto.MaskSecret`).
- Поля ввода ключей — `type="password"` с кнопкой показать/скрыть (локально, без отправки),
  `autocomplete="off"`/`new-password`; не помещать секреты в `data-*`, URL query и `localStorage`.
- Токен админки (если задан) хранить в памяти Alpine + sessionStorage, не в localStorage надолго.

## 5. Темы

- По умолчанию — **тёмная** тема. Светлая переключается через `document.documentElement.dataset.theme`.
- Все цвета — через CSS-переменные, определённые для `:root[data-theme="dark"]` и
  `:root[data-theme="light"]`; компоненты и Tailwind-токены ссылаются на переменные.
- Тема применяется до первой отрисовки: в `<head>` подключается обычный (не async) `assets/theme-init.js`,
  который читает `localStorage["ocpool.theme"]` (или настройку с сервера) и ставит `data-theme` на `<html>`.
  Никакого инлайн-скрипта (см. CSP).
- Выбор сохраняется в настройках (`theme`) через `PUT /api/v1/settings` и локально для мгновенного
  применения; при конфликте серверной настройки и localStorage приоритет у явного последнего выбора.
- Контраст текста/фона — не ниже WCAG AA (4.5:1 для обычного текста, 3:1 для крупного и графики).
  Проверять обе темы, включая состояния disabled, placeholder, ошибок и тостов.

## 6. SSE Live Logs и прогресс

- Логи: `new EventSource('/api/v1/logs/stream')`. SSE — это GET, CSRF-заголовок для него не нужен;
  если включён админ-пароль, SSE авторизуется через HttpOnly-сессионную cookie либо короткоживущий
  ticket в query (долгоживущий пароль в URL запрещён).
- EventSource сам реконнектится; дополнительно обрабатывать `onerror`: показать индикатор
  «переподключение…», а при `readyState === CLOSED` пересоздать соединение с экспоненциальной паузой
  (1→2→5→10 c, потолок 30 c), не более одного активного EventSource на раздел.
- Рендер логов — с ограничением числа DOM-строк (например, последние 1000) и троттлингом/батчингом
  через `requestAnimationFrame`; не добавлять по узлу на каждое событие без батча.
- Автопрокрутка только если пользователь уже внизу; при прокрутке вверх показывать кнопку «К новым».
- Прогресс скачивания sing-box и самообновления идёт через тот же SSE-хаб (`events.TypeUpdate`,
  `TypeSingbox`) с процентом/стадией; полоса прогресса с `role="progressbar"`, `aria-valuenow/min/max`.
- При уходе со страницы/закрытии раздела вызывать `eventSource.close()` и очищать таймеры.

## 7. i18n: ru (по умолчанию) и en

- Словари — обычные объекты в `assets/i18n/ru.js` и `en.js`, регистрируемые в Alpine-сторе:
  `window.OCPool_I18N = { ru: {...}, en: {...} }`.
- Ключи — иерархические (`nav.accounts`, `dashboard.kpi.rpm`, `accounts.add.title`). В разметке —
  `x-text="t('nav.accounts')"`; для плейсхолдеров/aria — `:placeholder="t('...')"` и `:aria-label`.
- Язык по умолчанию `ru`; переключатель в Настройках (и на шаге мастера); выбор сохраняется в
  `settings.language` (`SettingLanguage = "language"`) и в `localStorage["ocpool.lang"]`.
- Числа, даты, проценты форматировать через `Intl.*` с активной локалью; не хардкодить русские форматы
  в компонентах.
- Все пользовательские строки (включая тосты, ошибки валидации, aria-label, title, пустые состояния)
  проходят через `t()`; голый английский текст в разметке — дефект.
- Длина английских строк обычно больше — проверять вёрстку на en (кнопки, таблицы, бейджи).

## 8. Доступность (a11y) и адаптив

### 8.1 Семантика и клавиатура

- Один `<h1>` на экран; разделы — через `<nav>` + `<main>` + `<section aria-labelledby>`.
- Кнопки — `<button>`, ссылки — `<a href>`; не делать кликабельные `<div>`.
- У каждой иконки в кнопке — `aria-label` (или видимый текст + `aria-hidden="true"` на SVG).
- Все формы: `<label for>`/`aria-label`, связанные ошибки через `aria-describedby` + `aria-invalid`.
- Модальные окна: `role="dialog" aria-modal="true"`, фокус-ловушка, возврат фокуса, закрытие по `Esc`
  и клику на фон; фокус при открытии — на первом поле/кнопке.
- Дропдауны/табы/переключатели управляются с клавиатуры (стрелки, Home/End, Enter/Space); состояние
  отражать через `aria-expanded`, `aria-selected`, `role="tablist/tab/tabpanel"`.
- Видимый `:focus-visible` контур (не `outline: none` без замены); порядок фокуса соответствует визуальному.
- Тосты/живые регионы: `aria-live="polite"` для информационных, `role="alert"` для ошибок.
- Уважать `@media (prefers-reduced-motion: reduce)`: отключать/сокращать анимации и плавные прокрутки.

### 8.2 Адаптив

- Mobile-first; контрольные точки примерно 640/768/1024/1280 px. Проверять ширины 360, 768, 1440.
- На мобильном боковая навигация превращается в нижнюю панель или бургер-меню; таблицы аккаунтов/логов
  превращаются в карточки либо получают горизонтальный скролл с `role="region" tabindex="0"` и подписью.
- KPI-карточки дашборда перестраиваются 1→2→4 колонки; «Кольцо ключей» не должно вызывать горизонтальный
  скролл на 360 px.
- Минимальный размер цели касания ~44×44 px для основных действий; не полагаться только на hover.
- Плотные таблицы логов: моноширинный шрифт, перенос/обрезка с `title` и детальной модалкой.

## 9. Обязательные состояния каждого раздела

Для каждого раздела (Аккаунты, Прокси, OpenCode, Логи, Настройки) реализовать все четыре состояния:

1. **Загрузка** — скелетоны/спиннер с `aria-busy="true"`, не «пустой экран».
2. **Пустота** — иллюстрация (inline SVG), объяснение и основное действие (CTA): например для
   Аккаунтов — «Добавить первый ключ»/«Вставить список»; для Прокси — «Добавить VLESS/SOCKS ссылку».
3. **Ошибка** — понятное сообщение (без сырых стектрейсов и секретов), кнопка «Повторить»; при 401 —
   форма пароля; при 403 CSRF — перезагрузить страницу.
4. **Данные** — таблица/карточки, пагинация или виртуализация, фильтры, обновление.

Дополнительно: состояния сохранения кнопок (`saving` → disabled + спиннер → «Сохранено»),
подтверждение деструктивных действий (удаление аккаунта/прокси, откат конфига) через модалку с вводом
или явным подтверждением; optimistic UI только с откатом при ошибке.

## 10. Информационная архитектура (по ТЗ)

### 10.1 Мастер первого запуска — 3 шага, цель < 1 минуты

1. **Ключи и пул**: вставка списка API-ключей (построчно или CSV `label,key,proxy_uri`), выбор пула
   `Go` / `Zen Free` (можно оба); валидация формата, маскирование, счётчик распознанных ключей.
2. **Режим IP**: «Без прокси (быстрый старт)» или массовая вставка прокси/VLESS/AWG-ссылок; при
   наличии `awg://`/`xhttp` — индикатор «будет загружено ядро sing-box-lx» с прогрессом по SSE.
3. **OpenCode**: автопоиск `opencode.json(c)`, показ найденных файлов и статуса V1/V2, явное
   подтверждение «Платные провайдеры не изменяются», кнопка «Применить и начать работу» (dry-run diff
   → apply → проверка `/health`). После завершения выставляется `first_run_done`.

Мастер можно перезапустить из Настроек; он не должен быть единственным способом добавить данные.

### 10.2 Дашборд

- KPI-карточки: активные ключи (`active/total`, например `4/5`), текущий суммарный RPM и запросы за 24ч,
  медианный/средний TTFB (мс), «Предотвращено 429» (`saved_429`) и «Failover-спасений»
  (`failover_rescues`). Данные — из `/api/v1/dashboard` + живые обновления по SSE.
- Переключатель профиля скорости (стратегии) с описанием:
  - **«Макс. скорость»** = `burst_sticky` (1 запрос/ключ, spillover по EWMA);
  - **«Экономный кэш»** = `sticky_failover`;
  - **«Жёсткий круг»** = `strict_round_robin`;
  - дополнительно доступны `least_used`, `weighted_cycle` (в расширенных настройках).
    Переключение — через `PUT /api/v1/pools/{id}` без рестарта; показать тост и обновить состояние.
- Тумблер **«Турбо-дубль» (Hedged Requests)** с предупреждением о расходе дополнительной квоты;
  задержка `hedge_delay_ms` и список моделей — в настройках пула.
- Виджет **«Кольцо ключей»**: для каждого ключа — индикатор RPM-окна (`2/5 RPM`), `EWMA TTFB`,
  внешний IP/страна, цвет состояния (ACTIVE/SOFT_RPM/COOLDOWN_*/INVALID/DRAINING) и обратный отсчёт
  cooldown; клик — деталь аккаунта с кнопками test/reset-cooldown/drain.

### 10.3 Разделы

- **Аккаунты**: таблица/карточки, массовый импорт, тест ключа, reset cooldown, drain, редактирование
  веса/RPM-лимита/прокси, маскированные ключи, `ewma_ttfb_ms`, `learned_rpm_limit`.
- **Прокси и IP**: список узлов и подписок, массовый импорт URI, test-all с параллельной проверкой,
  страна/IP/задержка, подсветка дубликатов IP, статус sing-box (flavor/версия/запущен), установка/рестарт
  ядра с SSE-прогрессом.
- **OpenCode**: найденные конфиги, версия схемы V1/V2, визуальный diff (до/после) с подсветкой,
  dry-run, применить, откат из бэкапа, баннер Zen Model Drift с кнопкой синхронизации.
- **Живые логи**: SSE-поток + история `/api/v1/logs` с фильтрами по пулу/аккаунту/статусу/модели,
  пагинация, детальная модалка запроса (без секретов), автоочистка старше 14 дней на бэкенде.
- **Настройки**: порт и `auto_port_fallback`, язык, тема, `use_utls_chrome`, уведомления, автозапуск,
  flavor/путь/версия sing-box, GitHub PAT (зашифрован, поле password), канал обновлений и «Проверить
  обновления», экспорт/импорт `.ocpool-backup`, диагностический ZIP, сброс мастера.

## 11. Производительность и надёжность фронта

- Все внешние для Alpine библиотеки — только локальные файлы; никаких source maps с CDN в проде.
- Дебаунс поиска/фильтров ~250–300 мс; не слать запрос на каждый символ.
- Оптимистичные обновления допустимы только для настроек с последующим подтверждением; при ошибке —
  откат состояния и тост.
- Не хранить в реактивном состоянии огромные списки логов целиком: ограничивать окно и использовать
  пагинацию/виртуальный список.
- Проверять, что один и тот же SSE/таймер не создаётся повторно при переключении разделов (очистка в
  `Alpine.destroy()`/`beforeunload`).
- Никакого `eval`/`new Function` в собственном коде (кроме того, что внутри Alpine); никаких
  inline-обработчиков `onclick="..."` — только `x-on`/addEventListener.

## 12. Чек-лист перед сдачей фронтенда

- [ ] `Select-String` по `web/` не находит внешних URL, кроме разрешённых схемных namespace
      (`http://www.w3.org/2000/svg`) и явных ссылок в новой вкладке.
- [ ] Все ресурсы отдаются с origin `127.0.0.1:<port>`; в Network tab нет запросов к внешним хостам.
- [ ] `go build ./...` проходит с новым `embed.go`; бинарник содержит фронт (проверить на чистом каталоге).
- [ ] Тёмная тема по умолчанию, светлая работает без перезагрузки; нет вспышки светлого фона (theme-init).
- [ ] SSE логи и прогресс обновления работают, реконнект и очистка ресурсов проверены.
- [ ] Небезопасные `/api/v1` запросы проходят CSRF; запрос без `X-OCPool-Request`/с чужим Origin получает 403.
- [ ] ru/en полны, переключатель сохраняется; нет сырых ключей в разметке/состоянии.
- [ ] Клавиатура, фокус, ARIA, контраст, reduced-motion, адаптив 360/768/1440 проверены.
- [ ] У каждого раздела есть loading/empty/error/data состояния; деструктивные действия подтверждаются.
- [ ] Мастер 3 шага и все разделы ТЗ присутствуют; KPI и «Кольцо ключей» отображают реальные поля API.

## 13. Команды проверки

Сборка модуля с embed-фронтендом и статический анализ:

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; go build ./...; go vet ./...
```

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="1"; go test -race -count=1 ./...
```

Поиск запрещённых внешних ресурсов во фронтенде (ожидаются только w3.org namespace и явные ссылки):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; Get-ChildItem web -Recurse -File -Include *.html,*.js,*.css,*.svg | Select-String -Pattern 'https?://' | Where-Object { $_.Line -notmatch 'www\.w3\.org|127\.0\.0\.1|localhost' } | Select-Object Path,LineNumber,Line
```

Поиск CDN-маркеров (ожидается пустой вывод):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; Get-ChildItem web -Recurse -File | Select-String -Pattern 'cdn\.tailwindcss|unpkg\.com|jsdelivr|googleapis|gstatic|cdnjs' | Select-Object Path,LineNumber,Line
```

Проверка, что все локальные ссылки `/assets/`, `/vendor/`, `/img/` указывают на существующие файлы:

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $missing=@(); Get-ChildItem web -Recurse -Include *.html,*.js,*.css | Select-String -Pattern '(?:src|href)="/(?:assets|vendor|img)/[^"]+"' -AllMatches | ForEach-Object { $_.Matches } | ForEach-Object { $p = ($_.Value -replace '^(?:src|href)="','' -replace '"$','').TrimStart('/'); if (-not (Test-Path (Join-Path 'web' $p))) { $missing += $p } }; if ($missing) { "MISSING:"; $missing | Sort-Object -Unique } else { "ALL_LOCAL_REFS_OK" }
```

Проверка встроенных файлов в собранном бинарнике (после сборки console-варианта):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; if (Test-Path .\dist\ocpool-windows-amd64-console.exe) { Select-String -Path .\dist\ocpool-windows-amd64-console.exe -Pattern 'alpine.min.js','tailwind.css','OCPool' -SimpleMatch -List | Select-Object Pattern } else { "сначала собери console-бинарник (навык github-release-devops)" }
```

Ручной приёмочный проход (после появления `cmd/ocpool` и сборки/запуска):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:OCPOOL_DATA_DIR="D:\tmp\ocpool-ui-test"; go run .\cmd\ocpool
```

Затем в браузере на `http://127.0.0.1:18080`:

1. Мастер 3 шага; добавить тестовый ключ; дойти до дашборда.
2. DevTools → Network: включить запись, перезагрузить страницу; убедиться, что все запросы на
   `127.0.0.1:18080`, внешних доменов нет; SSE-запрос `/api/v1/logs/stream` в состоянии pending и получает события.
3. Проверить обе темы, ru/en, ширины 360/768/1440, клавиатурный проход и Esc в модалках.
4. На вкладке Network проверить заголовки ответа: CSP, `X-Content-Type-Options`, `Referrer-Policy`.
5. Проверить CSRF: в консоли браузера на чужом origin (или через изменённый Origin в curl) POST `/api/v1/settings`
   без `X-OCPool-Request` → 403; с заголовком и тем же Origin → проходит.

Быстрая curl-проверка CSRF и раздачи UI (когда сервер запущен):

```powershell
. D:\ocpool-dev.ps1; try { (Invoke-WebRequest -Uri "http://127.0.0.1:18080/" -UseBasicParsing).StatusCode } catch { $_.Exception.Message }; try { Invoke-WebRequest -Uri "http://127.0.0.1:18080/api/v1/settings" -Method POST -Body '{}' -ContentType 'application/json' -UseBasicParsing } catch { "CSRF_NO_HEADER_STATUS=$($_.Exception.Response.StatusCode.value__)" }
```
