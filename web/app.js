/* OCPool Web UI — Alpine.js приложение. 100% офлайн, без внешних зависимостей. */

const I18N = {
  ru: {
    loading: "Загрузка OCPool…",
    tagline: "пул бесплатных ключей",
    nav_main: "Основная навигация",
    nav_dashboard: "Дашборд", nav_accounts: "Аккаунты", nav_proxies: "Прокси и IP",
    nav_studio: "AI Studio", nav_sources: "Источники (роутер)",
    nav_opencode: "Интеграция OpenCode", nav_logs: "Живые логи", nav_settings: "Настройки",
    studio: "AI Studio — чат с бесплатными моделями",
    studio_hint: "Встроенный чат: запросы идут через пул по умолчанию с ротацией ключей/источников и автоматическим переключением.",
    studio_model: "Модель", studio_send: "Отправить", studio_clear: "Очистить",
    studio_placeholder: "Напиши сообщение… (Ctrl+Enter — отправить)",
    studio_empty: "Выбери модель и напиши сообщение — ответит бесплатный пул OCPool.",
    studio_thinking: "Модель думает…", studio_reasoning: "Размышления модели",
    studio_no_models: "Нет доступных моделей — проверь пул и источники на странице «Источники (роутер)».",
    you: "Вы",
    version: "Версия", status_online: "сервис работает", status_offline: "сервис недоступен",
    update_check: "Проверить обновления", update_now: "Обновить сейчас (1 клик)",
    update_available: "Доступно обновление", update_available_hint: "Скачивание с проверкой SHA256 и безопасной заменой exe.",
    update_available_short: "доступно", up_to_date: "актуальная версия",
    latest_version: "Последняя версия", current_version: "Текущая версия",
    drift_title: "Список моделей OpenCode изменился", sync_now: "Синхронизировать",
    retry: "Повторить",
    kpi_active_keys: "Активные ключи", kpi_in_cooldown: "в cooldown",
    kpi_rpm: "Текущий RPM", kpi_24h: "за 24ч",
    kpi_ttfb: "Средний TTFB", kpi_avg: "среднее",
    kpi_saved: "Предотвращено 429 + спасений", kpi_saved_429: "упреждено 429", kpi_failover: "failover",
    speed_profile: "Профиль скорости", speed_profile_hint: "стратегия применяется к выбранному пулу на лету",
    speed_max: "Макс. скорость (burst_sticky, 1 поток/ключ)", speed_cache: "Экономный кэш (sticky_failover)", speed_rr: "Жёсткий круг (strict_round_robin)",
    hedge: "Турбо-дубль (Hedged Requests)", hedge_hint: "Параллельная копия запроса на второй ключ — расходует доп. квоту",
    strategy: "Стратегия", pool: "Пул", pool_rpm_limit: "Мягкий лимит RPM", auto: "авто",
    max_concurrent: "Потоков на ключ", hedge_delay: "Задержка дубля", fallback_pool: "Резервный пул",
    key_ring: "Кольцо ключей", keys: "ключей", refresh: "Обновить", add_key: "Добавить ключ",
    no_keys: "В пуле пока нет ключей. Добавьте первый ключ, чтобы начать ротацию.",
    state_ACTIVE: "ACTIVE", state_SOFT_RPM_PAUSED: "SOFT RPM", state_COOLDOWN_RATE_LIMIT: "429 cooldown",
    state_COOLDOWN_QUOTA: "квота исчерпана", state_COOLDOWN_FREE_TIER_BLOCK: "FreeTier пауза",
    state_COOLDOWN_TRANSIENT: "временный сбой", state_COOLDOWN_PROXY: "проблема прокси",
    state_DRAINING: "DRAINING", state_INVALID: "INVALID", state_DISABLED: "отключён",
    rpm_window: "Окно RPM (60с)", ttfb: "TTFB", in_flight: "в полёте", cooldown: "Cooldown",
    last_error: "Ошибка", test: "Тест", reset: "Сбросить", enable: "Включить", drain: "Вывести", edit: "Изменить",
    all_pools: "Все пулы", bulk_import: "Массовый импорт", label_key: "Метка / ключ", state: "Состояние",
    proxy: "Прокси", requests: "Запросы", actions: "Действия", delete: "Удалить",
    strategy_burst_sticky: "burst_sticky — макс. скорость", strategy_sticky_failover: "sticky_failover — экономный кэш",
    strategy_strict_round_robin: "strict_round_robin — жёсткий круг", strategy_least_used: "least_used — наименьшая нагрузка",
    strategy_weighted_cycle: "weighted_cycle — взвешенный круг",
    proxies: "Прокси и IP", checking: "Проверка…", test_all: "Проверить все", add_proxy: "Добавить прокси",
    sources: "Источники пула (мульти-роутер)", src_priority: "Приоритет", src_models: "Модели",
    src_reset: "Сбросить cooldown", src_disabled: "выключен", disable: "Выключить",
    sources_hint: "Если у пула есть источники — он работает как мульти-роутер: модели берутся из карт источников, при отказе или лимите запрос автоматически переключается на следующий источник.",
    no_sources: "У этого пула нет источников — это обычный пул ключей.",
    nav_gstudio: "Google AI Studio",
    gstudio: "Google AI Studio (без API-ключа)",
    gstudio_hint: "Модели AI Studio через вашу веб-сессию Google — без API-ключа. OCPool откроет отдельное окно Chrome (ваш профиль не трогается), вставит сохранённые cookies и будет выполнять запросы через Playground AI Studio. Модели попадут в пул router и в OpenCode (opencode-free-pool).",
    gstudio_step: "Как подключить: откройте aistudio.google.com в Chrome → F12 → вкладка Network → обновите страницу (F5) → фильтр ListModels → клик по запросу → правая кнопка → Copy → Copy as cURL (bash). Вставьте сюда и нажмите «Подключить».",
    gstudio_input_ph: "Вставьте cURL запроса ListModels (или строку cookie: ...)",
    gstudio_connect: "Подключить", gstudio_refresh: "Обновить модели", gstudio_disconnect: "Отключить",
    gstudio_connected: "Cookies сохранены", gstudio_not_connected: "Не подключён",
    gstudio_cookies: "Cookies", gstudio_models: "Модели", gstudio_bridge: "Браузерный мост",
    gstudio_bridge_on: "запущен", gstudio_bridge_off: "остановлен",
    gstudio_logged_in: "вход подтверждён", gstudio_no_login: "вход не подтверждён",
    gstudio_chrome: "Chrome", gstudio_chrome_found: "найден", gstudio_chrome_missing: "не найден",
    gstudio_source: "Источник в роутере", gstudio_connect_ok: "AI Studio подключён",
    gstudio_refreshed: "Модели AI Studio обновлены", gstudio_disconnected: "AI Studio отключён",
    gstudio_new_models: "новые модели",
    duplicate_ip_warn: "Несколько прокси выходят с одного внешнего IP — это снижает эффективность обхода RPM",
    name: "Имя", protocol: "Протокол", external_ip: "Внешний IP", country: "Страна", latency: "Задержка",
    status: "Статус", port: "Порт", no_proxies: "Прокси не добавлены. Работает прямое подключение (direct).",
    singbox_title: "Ядро sing-box (sidecar)", running: "запущен", installed: "установлен", not_installed: "не установлен",
    core_flavor: "Профиль ядра", flavor_official: "Официальный sing-box 1.14.12", flavor_lx: "sing-box-lx 1.14.12-lx.65 (AWG/XHTTP/MASQUE)",
    restart: "Перезапустить", installing: "Установка…", install_core: "Установить ядро",
    singbox_hint: "Нужен для vless/vmess/trojan/ss/hy2/tuic/wg/awg/masque. Официальный профиль — базовые протоколы; sing-box-lx — AmneziaWG 3.x, XHTTP, MASQUE.",
    opencode_title: "Интеграция с OpenCode", find_configs: "Найти конфиги", check_drift: "Проверить дрейф моделей",
    isolation_note: "Платная изоляция: OCPool только добавляет провайдера opencode-free-pool. Встроенные opencode / opencode-go, auth.json и переменные окружения никогда не изменяются.",
    config_dir_env: "OPENCODE_CONFIG_DIR", not_set: "не задана", backups: "Бэкапы",
    no_opencode_config: "Конфигурация OpenCode не найдена.", create_config: "Создать",
    provider_pool: "Пул для провайдера", target_path: "Файл конфигурации",
    preview_diff: "Показать diff", apply_patch: "Применить", rollback: "Откатить",
    patch_changed: "Патч применён", no_changes: "Изменений нет", backup_created: "бэкап", restore: "Восстановить",
    live_logs: "Живые логи", live_on: "поток подключён", live_off: "поток переподключается",
    all_statuses: "Все статусы", resume: "Продолжить", pause: "Пауза", clear: "Очистить",
    live_stream: "Живой поток запросов и переключений", live_empty: "Ожидание событий…",
    request_history: "История запросов", time: "Время", account: "Аккаунт", model: "Модель", endpoint: "Эндпоинт",
    total: "Итого", tokens: "Токены", retries: "Ретраи", no_logs: "Журнал пуст", load_more: "Показать ещё",
    general: "Общие", language: "Язык", theme: "Тема", theme_dark: "Тёмная", theme_light: "Светлая",
    listen_port: "Порт Web UI / прокси", port_hint: "Изменение порта применится после перезапуска; baseURL в OpenCode обновится автоматически.",
    auto_port_fallback: "Авто-фолбэк при занятом порте", use_utls_chrome: "uTLS Chrome (обход TLS-фингерпринта WAF)",
    notifications: "Windows Toast-уведомления", autostart: "Автозапуск при входе в Windows",
    dual_auth: "dual_auth_headers (Bearer + x-api-key)", hedge_models: "Модели для «Турбо-дубля»",
    hedge_models_ph: "оставьте пустым — все быстрые модели; можно список через запятую",
    secrets: "Секреты и доступ", github_token: "GitHub Token (PAT)", secret_set_keep_empty: "задан — оставьте пустым, чтобы не менять",
    github_token_hint: "Нужен только для приватного репозитория релизов; хранится в зашифрованном виде.",
    admin_password: "Пароль администратора Web UI", admin_password_hint: "Опционально. Пусто — доступ только с 127.0.0.1 без пароля.",
    save_settings: "Сохранить настройки", saved: "Сохранено",
    updates: "Обновления", backup_diag: "Резервные копии и диагностика",
    export_backup: "Экспорт зашифрованного бэкапа", import_backup: "Импорт бэкапа", download_diag: "Диагностический ZIP",
    backup_hint: "Бэкап шифруется Argon2id + AES-256-GCM и переносим между машинами. Диагностика не содержит секретов.",
    wizard_title: "Мастер первого запуска", wiz_title_1: "Шаг 1 из 3 — Ключи и пулы", wiz_title_2: "Шаг 2 из 3 — Режим IP и прокси", wiz_title_3: "Шаг 3 из 3 — Интеграция с OpenCode",
    wiz_step1_pools: "Куда добавить ключи", wiz_step1_keys: "API-ключи OpenCode (по одному на строку)",
    wiz_keys_ph: "sk-…\nsk-…", wiz_keys_hint: "Формат строки: просто ключ, либо label,key, либо label,key,proxy_uri",
    wiz_ip_direct: "Без прокси (быстрый старт)", wiz_ip_proxy: "Добавить прокси / VLESS / AWG",
    wiz_direct_hint: "Все ключи будут выходить с одного IP. Для обхода RPM-лимитов добавьте прокси на шаге 2.",
    wiz_proxy_hint: "Каждая строка — ссылка vless://, vmess://, trojan://, ss://, hy2://, tuic://, wg://, awg://, socks5://, http://",
    wiz_core_needed: "Для выбранных ссылок требуется ядро sing-box", install_core_now: "Установить ядро",
    core_ready: "ядро готово", core_not_ready: "ядро ещё не установлено",
    wiz_agree: "Я понимаю и подтверждаю изоляцию: встроенные провайдеры opencode / opencode-go, auth.json и переменные окружения НЕ изменяются — добавляется только кастомный провайдер opencode-free-pool.",
    skip: "Пропустить", back: "Назад", next: "Далее", apply_and_start: "Применить и начать работу",
    edit_key: "Редактировать ключ", label: "Метка", label_optional: "необязательно",
    api_key_optional: "API-ключ (оставьте пустым, чтобы не менять)", no_proxy_direct: "Без прокси (direct)",
    proxy_mode: "Режим прокси", weight: "Вес", rpm_soft_limit: "Мягкий лимит RPM",
    cancel: "Отмена", save: "Сохранить",
    bulk_import_keys: "Массовый импорт ключей", bulk_keys_ph: "key-1\nlabel-2,key-2\nlabel-3,key-3,socks5://user:pass@host:1080",
    bulk_keys_hint: "Строки: key | label,key | label,key,proxy_uri. Дубликаты в пуле пропускаются.",
    added: "Добавлено", skipped: "Пропущено", close: "Закрыть", import: "Импортировать",
    name_optional: "необязательно", bulk_import_proxies: "Массовый импорт прокси",
    bulk_proxies_hint: "По одной ссылке на строку. Дубликаты пропускаются. Sidecar-ссылки требуют установленное ядро sing-box.",
    export_hint: "Введите пароль шифрования бэкапа (минимум 8 символов). Файл .ocpool-backup содержит все ключи, прокси и настройки в зашифрованном виде.",
    backup_password: "Пароль бэкапа", min8: "минимум 8 символов", backup_file: "Файл .ocpool-backup",
    auth_title: "Вход в OCPool", auth_hint: "Введите пароль администратора, установленный в настройках.", sign_in: "Войти",
    err_network: "Сервис OCPool недоступен", auth_required: "Требуется вход",
    confirm_delete: "Удалить без возможности восстановления?",
    copy: "Копировать", copied: "Скопировано",
    no_data: "нет данных", direct: "direct",
    updating_restart: "Перезапуск и ожидание новой версии…",
    update_timeout: "Сервер не перезапустился — проверьте вручную",
    unit_s: "с", unit_m: "м", unit_h: "ч",
  },
  en: {
    loading: "Loading OCPool…",
    tagline: "free key pool",
    nav_main: "Main navigation",
    nav_dashboard: "Dashboard", nav_accounts: "Accounts", nav_proxies: "Proxies & IP",
    nav_studio: "AI Studio", nav_sources: "Sources (router)",
    nav_opencode: "OpenCode integration", nav_logs: "Live logs", nav_settings: "Settings",
    studio: "AI Studio — chat with free models",
    studio_hint: "Built-in chat: requests go through the default pool with key/source rotation and automatic switching.",
    studio_model: "Model", studio_send: "Send", studio_clear: "Clear",
    studio_placeholder: "Type a message… (Ctrl+Enter to send)",
    studio_empty: "Pick a model, type a message — the OCPool free pool will answer.",
    studio_thinking: "Model is thinking…", studio_reasoning: "Model reasoning",
    studio_no_models: "No models available — check the pool and sources on the Sources (router) page.",
    you: "You",
    version: "Version", status_online: "service online", status_offline: "service offline",
    update_check: "Check for updates", update_now: "Update now (1 click)",
    update_available: "Update available", update_available_hint: "Download with SHA256 verification and safe exe replacement.",
    update_available_short: "available", up_to_date: "up to date",
    latest_version: "Latest version", current_version: "Current version",
    drift_title: "OpenCode model list has changed", sync_now: "Sync now",
    retry: "Retry",
    kpi_active_keys: "Active keys", kpi_in_cooldown: "in cooldown",
    kpi_rpm: "Current RPM", kpi_24h: "last 24h",
    kpi_ttfb: "Average TTFB", kpi_avg: "avg",
    kpi_saved: "429 prevented + saved", kpi_saved_429: "429 avoided", kpi_failover: "failover",
    speed_profile: "Speed profile", speed_profile_hint: "strategy is applied to the selected pool on the fly",
    speed_max: "Max speed (burst_sticky, 1 stream/key)", speed_cache: "Cache saver (sticky_failover)", speed_rr: "Strict round robin (strict_round_robin)",
    hedge: "Turbo double (Hedged Requests)", hedge_hint: "Parallel copy on a second key — consumes extra quota",
    strategy: "Strategy", pool: "Pool", pool_rpm_limit: "Soft RPM limit", auto: "auto",
    max_concurrent: "Streams per key", hedge_delay: "Hedge delay", fallback_pool: "Fallback pool",
    key_ring: "Key ring", keys: "keys", refresh: "Refresh", add_key: "Add key",
    no_keys: "No keys in this pool yet. Add the first key to start rotation.",
    state_ACTIVE: "ACTIVE", state_SOFT_RPM_PAUSED: "SOFT RPM", state_COOLDOWN_RATE_LIMIT: "429 cooldown",
    state_COOLDOWN_QUOTA: "quota exhausted", state_COOLDOWN_FREE_TIER_BLOCK: "FreeTier pause",
    state_COOLDOWN_TRANSIENT: "transient failure", state_COOLDOWN_PROXY: "proxy issue",
    state_DRAINING: "DRAINING", state_INVALID: "INVALID", state_DISABLED: "disabled",
    rpm_window: "RPM window (60s)", ttfb: "TTFB", in_flight: "in flight", cooldown: "Cooldown",
    last_error: "Error", test: "Test", reset: "Reset", enable: "Enable", drain: "Drain", edit: "Edit",
    all_pools: "All pools", bulk_import: "Bulk import", label_key: "Label / key", state: "State",
    proxy: "Proxy", requests: "Requests", actions: "Actions", delete: "Delete",
    strategy_burst_sticky: "burst_sticky — max speed", strategy_sticky_failover: "sticky_failover — cache saver",
    strategy_strict_round_robin: "strict_round_robin — strict circle", strategy_least_used: "least_used — least loaded",
    strategy_weighted_cycle: "weighted_cycle — weighted cycle",
    proxies: "Proxies & IP", checking: "Checking…", test_all: "Test all", add_proxy: "Add proxy",
    sources: "Pool sources (multi-router)", src_priority: "Priority", src_models: "Models",
    src_reset: "Reset cooldown", src_disabled: "disabled", disable: "Disable",
    sources_hint: "A pool with sources works as a multi-router: models come from the source model maps, and requests automatically switch to the next source on failure or limit.",
    no_sources: "This pool has no sources — it is a regular key pool.",
    nav_gstudio: "Google AI Studio",
    gstudio: "Google AI Studio (no API key)",
    gstudio_hint: "AI Studio models via your Google web session — no API key. OCPool opens a separate Chrome window (your profile is not touched), injects the saved cookies and runs requests through the AI Studio Playground. Models appear in the router pool and in OpenCode (opencode-free-pool).",
    gstudio_step: "How to connect: open aistudio.google.com in Chrome → F12 → Network → reload the page (F5) → filter ListModels → click the request → right click → Copy → Copy as cURL (bash). Paste it here and press Connect.",
    gstudio_input_ph: "Paste the cURL of the ListModels request (or a cookie: ... header)",
    gstudio_connect: "Connect", gstudio_refresh: "Refresh models", gstudio_disconnect: "Disconnect",
    gstudio_connected: "Cookies saved", gstudio_not_connected: "Not connected",
    gstudio_cookies: "Cookies", gstudio_models: "Models", gstudio_bridge: "Browser bridge",
    gstudio_bridge_on: "running", gstudio_bridge_off: "stopped",
    gstudio_logged_in: "signed in", gstudio_no_login: "sign-in not confirmed",
    gstudio_chrome: "Chrome", gstudio_chrome_found: "found", gstudio_chrome_missing: "not found",
    gstudio_source: "Router source", gstudio_connect_ok: "AI Studio connected",
    gstudio_refreshed: "AI Studio models refreshed", gstudio_disconnected: "AI Studio disconnected",
    gstudio_new_models: "new models",
    duplicate_ip_warn: "Several proxies share the same external IP — this weakens RPM-bypass efficiency",
    name: "Name", protocol: "Protocol", external_ip: "External IP", country: "Country", latency: "Latency",
    status: "Status", port: "Port", no_proxies: "No proxies added. Direct connection is used.",
    singbox_title: "sing-box core (sidecar)", running: "running", installed: "installed", not_installed: "not installed",
    core_flavor: "Core profile", flavor_official: "Official sing-box 1.14.12", flavor_lx: "sing-box-lx 1.14.12-lx.65 (AWG/XHTTP/MASQUE)",
    restart: "Restart", installing: "Installing…", install_core: "Install core",
    singbox_hint: "Required for vless/vmess/trojan/ss/hy2/tuic/wg/awg/masque. Official profile — base protocols; sing-box-lx — AmneziaWG 3.x, XHTTP, MASQUE.",
    opencode_title: "OpenCode integration", find_configs: "Find configs", check_drift: "Check model drift",
    isolation_note: "Paid-session isolation: OCPool only adds the opencode-free-pool provider. Built-in opencode / opencode-go providers, auth.json and environment variables are never modified.",
    config_dir_env: "OPENCODE_CONFIG_DIR", not_set: "not set", backups: "Backups",
    no_opencode_config: "No OpenCode configuration found.", create_config: "Create",
    provider_pool: "Pool for provider", target_path: "Configuration file",
    preview_diff: "Preview diff", apply_patch: "Apply", rollback: "Rollback",
    patch_changed: "Patch applied", no_changes: "No changes", backup_created: "backup", restore: "Restore",
    live_logs: "Live logs", live_on: "stream connected", live_off: "reconnecting",
    all_statuses: "All statuses", resume: "Resume", pause: "Pause", clear: "Clear",
    live_stream: "Live requests and failover stream", live_empty: "Waiting for events…",
    request_history: "Request history", time: "Time", account: "Account", model: "Model", endpoint: "Endpoint",
    total: "Total", tokens: "Tokens", retries: "Retries", no_logs: "Log is empty", load_more: "Load more",
    general: "General", language: "Language", theme: "Theme", theme_dark: "Dark", theme_light: "Light",
    listen_port: "Web UI / proxy port", port_hint: "Port change applies after restart; OpenCode baseURL is re-synced automatically.",
    auto_port_fallback: "Auto fallback on busy port", use_utls_chrome: "uTLS Chrome (WAF TLS fingerprint bypass)",
    notifications: "Windows Toast notifications", autostart: "Start with Windows",
    dual_auth: "dual_auth_headers (Bearer + x-api-key)", hedge_models: "Models for Turbo double",
    hedge_models_ph: "leave empty for all fast models; or comma-separated list",
    secrets: "Secrets & access", github_token: "GitHub Token (PAT)", secret_set_keep_empty: "set — leave empty to keep",
    github_token_hint: "Needed only for a private releases repository; stored encrypted.",
    admin_password: "Web UI admin password", admin_password_hint: "Optional. Empty — loopback access without password.",
    save_settings: "Save settings", saved: "Saved",
    updates: "Updates", backup_diag: "Backups & diagnostics",
    export_backup: "Export encrypted backup", import_backup: "Import backup", download_diag: "Diagnostics ZIP",
    backup_hint: "Backup is encrypted with Argon2id + AES-256-GCM and portable across machines. Diagnostics contains no secrets.",
    wizard_title: "First-run wizard", wiz_title_1: "Step 1 of 3 — Keys & pools", wiz_title_2: "Step 2 of 3 — IP mode & proxies", wiz_title_3: "Step 3 of 3 — OpenCode integration",
    wiz_step1_pools: "Where to add keys", wiz_step1_keys: "OpenCode API keys (one per line)",
    wiz_keys_ph: "sk-…\nsk-…", wiz_keys_hint: "Line format: key, or label,key, or label,key,proxy_uri",
    wiz_ip_direct: "No proxy (quick start)", wiz_ip_proxy: "Add proxies / VLESS / AWG",
    wiz_direct_hint: "All keys will use one IP. Add proxies on step 2 to bypass RPM limits.",
    wiz_proxy_hint: "One URI per line: vless://, vmess://, trojan://, ss://, hy2://, tuic://, wg://, awg://, socks5://, http://",
    wiz_core_needed: "Selected links require the sing-box core", install_core_now: "Install core",
    core_ready: "core ready", core_not_ready: "core not installed yet",
    wiz_agree: "I understand and confirm isolation: built-in opencode / opencode-go providers, auth.json and environment variables are NOT modified — only the custom opencode-free-pool provider is added.",
    skip: "Skip", back: "Back", next: "Next", apply_and_start: "Apply and start",
    edit_key: "Edit key", label: "Label", label_optional: "optional",
    api_key_optional: "API key (leave empty to keep)", no_proxy_direct: "No proxy (direct)",
    proxy_mode: "Proxy mode", weight: "Weight", rpm_soft_limit: "Soft RPM limit",
    cancel: "Cancel", save: "Save",
    bulk_import_keys: "Bulk key import", bulk_keys_ph: "key-1\nlabel-2,key-2\nlabel-3,key-3,socks5://user:pass@host:1080",
    bulk_keys_hint: "Lines: key | label,key | label,key,proxy_uri. Duplicates in a pool are skipped.",
    added: "Added", skipped: "Skipped", close: "Close", import: "Import",
    name_optional: "optional", bulk_import_proxies: "Bulk proxy import",
    bulk_proxies_hint: "One URI per line. Duplicates are skipped. Sidecar links require the sing-box core.",
    export_hint: "Enter the backup encryption password (min 8 chars). The .ocpool-backup file contains all keys, proxies and settings encrypted.",
    backup_password: "Backup password", min8: "min 8 characters", backup_file: ".ocpool-backup file",
    auth_title: "Sign in to OCPool", auth_hint: "Enter the admin password configured in settings.", sign_in: "Sign in",
    err_network: "OCPool service is unavailable", auth_required: "Sign-in required",
    confirm_delete: "Delete permanently?",
    copy: "Copy", copied: "Copied",
    no_data: "no data", direct: "direct",
    updating_restart: "Restarting and waiting for the new version…",
    update_timeout: "Server did not restart — check manually",
    unit_s: "s", unit_m: "m", unit_h: "h",
  },
};

const ICONS = {
  dashboard: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><rect x="3" y="3" width="7" height="9" rx="1.5"/><rect x="14" y="3" width="7" height="5" rx="1.5"/><rect x="14" y="12" width="7" height="9" rx="1.5"/><rect x="3" y="16" width="7" height="5" rx="1.5"/></svg>',
  accounts: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><circle cx="8" cy="15" r="4"/><path d="M10.8 12.2 20 3m-3 0h3v3M15 8l2 2"/></svg>',
  proxies: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c2.5 2.7 4 5.8 4 9s-1.5 6.3-4 9c-2.5-2.7-4-5.8-4-9s1.5-6.3 4-9z"/></svg>',
  opencode: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="m8 6-6 6 6 6M16 6l6 6-6 6M14 4l-4 16"/></svg>',
  logs: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><path d="M4 6h16M4 12h16M4 18h10"/></svg>',
  settings: '<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" aria-hidden="true"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .34 1.87l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.7 1.7 0 0 0-1.87-.34 1.7 1.7 0 0 0-1 1.55V21a2 2 0 1 1-4 0v-.09a1.7 1.7 0 0 0-1.1-1.55 1.7 1.7 0 0 0-1.87.34l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06A1.7 1.7 0 0 0 4.6 15a1.7 1.7 0 0 0-1.55-1H3a2 2 0 1 1 0-4h.09A1.7 1.7 0 0 0 4.6 9a1.7 1.7 0 0 0-.34-1.87l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06A1.7 1.7 0 0 0 9 4.6a1.7 1.7 0 0 0 1-1.55V3a2 2 0 1 1 4 0v.09a1.7 1.7 0 0 0 1 1.55 1.7 1.7 0 0 0 1.87-.34l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06A1.7 1.7 0 0 0 19.4 9c.14.6.67 1.03 1.28 1.05H21a2 2 0 1 1 0 4h-.09a1.7 1.7 0 0 0-1.55 1z"/></svg>',
};

function app() {
  return {
    ready: false,
    section: "dashboard",
    lang: "ru",
    theme: "dark",
    backendOk: true,
    version: { version: "", commit: "", build_date: "" },
    authToken: sessionStorage.getItem("ocpool_admin_token") || "",
    showPasswordModal: false,
    passwordInput: "",
    passwordError: "",

    navItems: [
      { id: "dashboard", key: "nav_dashboard", nav: "nav_dashboard", icon: ICONS.dashboard },
      { id: "studio", key: "nav_studio", nav: "nav_studio", icon: ICONS.opencode },
      { id: "accounts", key: "nav_accounts", nav: "nav_accounts", icon: ICONS.accounts },
      { id: "proxies", key: "nav_proxies", nav: "nav_proxies", icon: ICONS.proxies },
      { id: "sources", key: "nav_sources", nav: "nav_sources", icon: ICONS.proxies },
      { id: "gstudio", key: "nav_gstudio", nav: "nav_gstudio", icon: ICONS.dashboard },
      { id: "opencode", key: "nav_opencode", nav: "nav_opencode", icon: ICONS.opencode },
      { id: "logs", key: "nav_logs", nav: "nav_logs", icon: ICONS.logs },
      { id: "settings", key: "nav_settings", nav: "nav_settings", icon: ICONS.settings },
    ],

    dashboard: null,
    dashboardError: "",
    pools: [],
    poolId: "go",
    accounts: [],
    accountsLoading: false,
    accountsError: "",
    accountFilterPool: "",
    testState: {},
    proxies: [],
    proxiesError: "",
    proxiesTesting: false,
    proxyResults: null,
    sources: [],
    sourcesError: "",
    gstudio: { status: null, input: "", busy: false, error: "", message: "" },
    studio: { models: [], model: "", messages: [], input: "", busy: false, error: "", poolName: "" },
    singbox: { installed: false, running: false, flavor: "official", version: "", last_error: "" },
    singboxFlavor: "official",
    singboxBusy: false,
    singboxInstalling: false,
    singboxProgress: 0,
    singboxStage: "",
    logs: [],
    logsTotal: 0,
    logsLoading: false,
    logsError: "",
    logFilterPool: "",
    logFilterStatus: "",
    livePaused: false,
    liveLines: [],
    liveSeq: 0,
    sseConnected: false,
    eventSource: null,
    settings: {},
    settingsForm: {},
    settingsSaving: false,
    settingsSaved: false,
    toasts: [],
    toastSeq: 0,
    nowTick: 0,
    dashboardTimer: null,
    clockTimer: null,
    pollTimer: null,

    strategies: [
      { id: "burst_sticky" }, { id: "sticky_failover" }, { id: "strict_round_robin" },
      { id: "least_used" }, { id: "weighted_cycle" },
    ],

    update: { info: null, checking: false, applying: false, progress: 0, stage: "", error: "" },

    opencode: {
      detect: null, path: "", poolId: "go", busy: false, result: null, diff: "",
      backups: [], drift: null, driftLoading: false, error: "",
    },

    modals: {
      account: false, accountEdit: null, accountForm: {}, accountError: "", accountBusy: false,
      bulkAccounts: false, bulkText: "", bulkPool: "go", bulkResult: null, bulkBusy: false,
      proxyAdd: false, proxyForm: { name: "", uri: "" },
      bulkProxies: false, bulkProxyText: "", bulkProxyResult: null,
      backupExport: false, backupImport: false, backupPassword: "", backupFile: null,
      backupResult: null, backupError: "", backupBusy: false,
    },

    wizard: {
      open: false, step: 1, error: "", pools: ["go"], keysText: "",
      ipMode: "direct", proxyText: "", flavor: "official", agree: false, busy: false,
    },

    // ---------- i18n ----------
    t(key) {
      const dict = I18N[this.lang] || I18N.ru;
      if (dict[key] != null) return dict[key];
      if (I18N.ru[key] != null) return I18N.ru[key];
      return key;
    },

    // ---------- lifecycle ----------
    async init() {
      const savedTheme = localStorage.getItem("ocpool_theme");
      const savedLang = localStorage.getItem("ocpool_lang");
      if (savedTheme) this.theme = savedTheme;
      if (savedLang) this.lang = savedLang;
      this.applyThemeLocal();
      this.applyLangLocal();

      try {
        this.version = await this.api("/version");
        this.backendOk = true;
      } catch (e) {
        this.backendOk = false;
      }
      await this.loadSettings(true);
      await this.loadPools();
      await Promise.all([
        this.loadDashboard(),
        this.loadAccounts(),
        this.loadProxies(),
        this.loadSources(),
        this.loadStudio(),
        this.loadGStudio(),
        this.loadSingbox(),
      ]);
      this.syncPoolControls();
      this.connectSSE();

      this.clockTimer = setInterval(() => { this.nowTick = Date.now(); }, 1000);
      this.dashboardTimer = setInterval(() => {
        if (this.ready && this.section === "dashboard") this.loadDashboard(true);
      }, 5000);
      if ((this.settings.first_run_done || "0") !== "1" && this.accounts.length === 0) {
        this.wizard.open = true;
      }
      this.ready = true;
      if (this.accounts.length > 0) {
        setTimeout(() => { if (this.accounts.length) this.checkDrift(true); }, 15000);
      }
    },

    // ---------- API ----------
    async api(path, opts = {}) {
      const headers = Object.assign({}, opts.headers || {});
      let body = opts.body;
      if (body && typeof body !== "string" && !(body instanceof FormData)) {
        body = JSON.stringify(body);
        headers["Content-Type"] = "application/json";
      }
      if (this.authToken) headers["X-Admin-Token"] = this.authToken;
      let res;
      try {
        res = await fetch("/api/v1" + path, {
          method: opts.method || "GET",
          credentials: "same-origin",
          headers,
          body,
        });
      } catch (e) {
        this.backendOk = false;
        throw new Error(this.t("err_network"));
      }
      this.backendOk = true;
      if (res.status === 401) {
        this.showPasswordModal = true;
        throw new Error(this.t("auth_required"));
      }
      if (opts.raw) {
        if (!res.ok) throw new Error("HTTP " + res.status);
        return res;
      }
      const ct = res.headers.get("content-type") || "";
      let data = null;
      if (ct.includes("json")) {
        data = await res.json().catch(() => null);
      }
      if (!res.ok) {
        let msg = "HTTP " + res.status;
        if (data && data.error) msg = data.error.message || JSON.stringify(data.error);
        throw new Error(msg);
      }
      return data;
    },

    async streamFetch(path, opts, onEvent) {
      const headers = { "Content-Type": "application/json" };
      if (this.authToken) headers["X-Admin-Token"] = this.authToken;
      if (opts && opts.headers) Object.assign(headers, opts.headers);
      const res = await fetch("/api/v1" + path, {
        method: (opts && opts.method) || "POST",
        credentials: "same-origin",
        headers,
        body: opts && opts.body ? JSON.stringify(opts.body) : undefined,
      });
      if (res.status === 401) { this.showPasswordModal = true; throw new Error(this.t("auth_required")); }
      if (!res.ok) {
        let msg = "HTTP " + res.status;
        try { const j = await res.json(); msg = (j.error && j.error.message) || msg; } catch (e) {}
        throw new Error(msg);
      }
      const reader = res.body.getReader();
      const dec = new TextDecoder();
      let buf = "";
      for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        let idx;
        while ((idx = buf.indexOf("\n\n")) >= 0) {
          const chunk = buf.slice(0, idx);
          buf = buf.slice(idx + 2);
          for (const line of chunk.split("\n")) {
            if (line.startsWith("data:")) {
              try { onEvent(JSON.parse(line.slice(5).trim())); } catch (e) {}
            }
          }
        }
      }
    },

    // ---------- SSE ----------
    connectSSE() {
      if (this.eventSource) { try { this.eventSource.close(); } catch (e) {} }
      let url = "/api/v1/logs/stream";
      if (this.authToken) url += "?token=" + encodeURIComponent(this.authToken);
      const es = new EventSource(url);
      this.eventSource = es;
      es.onopen = () => { this.sseConnected = true; };
      es.onerror = () => { this.sseConnected = false; };
      es.onmessage = (m) => {
        try { this.handleEvent(JSON.parse(m.data)); } catch (e) {}
      };
    },

    handleEvent(ev) {
      if (!ev || !ev.type) return;
      if (ev.type === "hello") return;
      const d = ev.data || {};
      let text = "";
      let kind = ev.type;
      switch (ev.type) {
        case "request":
          text = `${d.account_label || ""} ${d.model || ""} → ${d.status} · TTFB ${d.ttfb_ms != null ? d.ttfb_ms + " ms" : "—"} · ${d.total_ms != null ? d.total_ms + " ms" : "—"}${d.retries ? " · retries " + d.retries : ""}${d.hedged ? " · hedge" : ""}`;
          break;
        case "switch":
          text = `${d.kind || d.reason || "switch"} ${d.from ? "from " + d.from + " " : ""}${d.to ? "to " + d.to : (d.account_id || "")}`;
          break;
        case "state":
          text = `${d.account_id || ""} → ${d.state || ""}`;
          break;
        case "log":
          text = d.message || JSON.stringify(d);
          break;
        case "notification":
          text = d.message || "";
          if (d.level === "error") this.toast(text, "error");
          else if (d.level === "warning") this.toast(text, "info");
          this.loadAccounts(true);
          break;
        case "singbox":
          this.singbox = Object.assign({}, this.singbox || {}, d);
          break;
        case "update":
          if (d.event === "available" && d.info) {
            this.update.info = d.info;
            this.toast(this.t("update_available") + ": " + d.info.latest_version, "info");
          } else if (d.stage && this.update.applying) {
            if (d.percent != null) this.update.progress = d.percent;
            this.update.stage = d.message || d.stage;
          }
          break;
        default:
          text = JSON.stringify(d);
      }
      if (!text) return;
      if (!this.livePaused) {
        this.liveLines.unshift({ id: ++this.liveSeq, time: ev.time || new Date().toISOString(), kind, text });
        if (this.liveLines.length > 300) this.liveLines.length = 300;
      }
    },

    // ---------- i18n/theme helpers ----------
    applyLangLocal() {
      document.documentElement.setAttribute("lang", this.lang);
      localStorage.setItem("ocpool_lang", this.lang);
    },
    applyThemeLocal() {
      document.documentElement.setAttribute("data-theme", this.theme);
      localStorage.setItem("ocpool_theme", this.theme);
    },
    applyLanguageLocal() {
      this.lang = this.settingsForm.language || "ru";
      this.applyLangLocal();
    },
    applyThemeFromForm() {
      this.theme = this.settingsForm.theme === "light" ? "light" : "dark";
      this.applyThemeLocal();
    },
    async setLang(v) {
      this.lang = v === "en" ? "en" : "ru";
      this.settingsForm.language = this.lang;
      this.applyLangLocal();
      try { await this.api("/settings", { method: "PUT", body: { language: this.lang } }); } catch (e) {}
    },
    async toggleTheme() {
      this.theme = this.theme === "dark" ? "light" : "dark";
      this.settingsForm.theme = this.theme;
      this.applyThemeLocal();
      try { await this.api("/settings", { method: "PUT", body: { theme: this.theme } }); } catch (e) {}
    },

    toast(text, kind = "info") {
      const id = ++this.toastSeq;
      this.toasts.push({ id, text: String(text), kind });
      setTimeout(() => this.dismissToast(id), 6000);
    },
    dismissToast(id) {
      this.toasts = this.toasts.filter((x) => x.id !== id);
    },

    async go(section) {
      this.section = section;
      try { window.scrollTo({ top: 0, behavior: "instant" }); } catch (e) {}
      try {
        if (section === "dashboard") { await Promise.all([this.loadDashboard(), this.loadAccounts(), this.loadPools()]); }
        else if (section === "accounts") { await Promise.all([this.loadAccounts(), this.loadProxies()]); }
        else if (section === "proxies") { await Promise.all([this.loadProxies(), this.loadSingbox()]); }
        else if (section === "sources") { await this.loadSources(); }
        else if (section === "gstudio") { await this.loadGStudio(); }
        else if (section === "studio") { await this.loadStudio(); }
        else if (section === "opencode") { if (!this.opencode.detect) await this.detectOpencode(); }
        else if (section === "logs") { await this.loadLogs(true); }
        else if (section === "settings") { await this.loadSettings(false); }
      } catch (e) { this.toast(e.message, "error"); }
    },

    // ---------- formatting ----------
    fmtNum(n) {
      const v = Number(n || 0);
      try { return v.toLocaleString(this.lang === "ru" ? "ru-RU" : "en-US"); } catch (e) { return String(v); }
    },
    fmtMs(v) { return Math.round(Number(v || 0)) + " ms"; },
    fmtTime(iso) {
      if (!iso) return "";
      const d = new Date(iso);
      if (isNaN(d.getTime())) return String(iso);
      try { return d.toLocaleTimeString(this.lang === "ru" ? "ru-RU" : "en-US", { hour12: false }); } catch (e) { return d.toISOString().slice(11, 19); }
    },
    fmtDate(iso) {
      if (!iso) return "";
      const d = new Date(iso);
      if (isNaN(d.getTime())) return String(iso);
      try { return d.toLocaleString(this.lang === "ru" ? "ru-RU" : "en-US", { hour12: false }); } catch (e) { return d.toISOString(); }
    },
    fmtDuration(sec) {
      sec = Math.max(0, Math.floor(sec));
      const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60), s = sec % 60;
      const u = [this.t("unit_h"), this.t("unit_m"), this.t("unit_s")];
      if (h > 0) return `${h}${u[0]} ${String(m).padStart(2, "0")}${u[1]}`;
      if (m > 0) return `${m}${u[1]} ${String(s).padStart(2, "0")}${u[2]}`;
      return `${s}${u[2]}`;
    },

    // ---------- pools / dashboard ----------
    get currentPool() {
      return this.pools.find((p) => p.id === this.poolId) || null;
    },
    get poolAccounts() {
      return this.accounts.filter((a) => a.pool_id === this.poolId);
    },
    get filteredAccounts() {
      if (!this.accountFilterPool) return this.accounts;
      return this.accounts.filter((a) => a.pool_id === this.accountFilterPool);
    },
    get proxyDuplicates() {
      const seen = {};
      for (const p of this.proxies) {
        if (!p.external_ip) continue;
        seen[p.external_ip] = (seen[p.external_ip] || 0) + 1;
      }
      return Object.keys(seen).filter((k) => seen[k] > 1);
    },

    async loadPools() {
      const pools = await this.api("/pools");
      this.pools = pools || [];
      if (!this.pools.some((p) => p.id === this.poolId)) {
        const def = this.pools.find((p) => p.is_default) || this.pools[0];
        this.poolId = def ? def.id : "go";
      }
      if (!this.pools.some((p) => p.id === this.opencode.poolId)) {
        const def = this.pools.find((p) => p.is_default) || this.pools[0];
        this.opencode.poolId = def ? def.id : "go";
      }
      if (!this.modals.bulkPool || !this.pools.some((p) => p.id === this.modals.bulkPool)) {
        this.modals.bulkPool = this.poolId;
      }
    },

    async loadDashboard(silent) {
      try {
        this.dashboard = await this.api("/dashboard");
        this.dashboardError = "";
      } catch (e) {
        if (!silent) this.dashboardError = e.message;
      }
    },

    syncPoolControls() {
      if (this.currentPool && this.settingsForm.hedge_models == null) return;
    },

    async applySpeedProfile(strategy) {
      if (!this.currentPool) return;
      try {
        const body = { strategy };
        if (strategy === "burst_sticky") body.max_concurrent_per_key = 1;
        await this.api("/pools/" + encodeURIComponent(this.poolId), { method: "PUT", body });
        await this.loadPools();
        this.toast(this.t("speed_profile") + ": " + this.t("strategy_" + strategy), "ok");
        this.loadDashboard(true);
      } catch (e) { this.toast(e.message, "error"); }
    },

    async applyStrategy(strategy) {
      if (!strategy) return;
      await this.applySpeedProfile(strategy);
    },

    async toggleHedge() {
      if (!this.currentPool) return;
      try {
        await this.api("/pools/" + encodeURIComponent(this.poolId), {
          method: "PUT",
          body: { hedge_enabled: !this.currentPool.hedge_enabled },
        });
        await this.loadPools();
        this.toast(this.t("hedge") + ": " + (this.currentPool.hedge_enabled ? "ON" : "OFF"), "ok");
      } catch (e) { this.toast(e.message, "error"); }
    },

    // ---------- accounts ----------
    async loadAccounts(silent) {
      if (!silent) this.accountsLoading = true;
      try {
        this.accounts = (await this.api("/accounts")) || [];
        this.accountsError = "";
      } catch (e) {
        if (!silent) this.accountsError = e.message;
        if (!silent) this.toast(e.message, "error");
      } finally {
        this.accountsLoading = false;
      }
    },

    proxyName(id) {
      if (!id) return "";
      const p = this.proxies.find((x) => x.id === id);
      return p ? p.name : "";
    },

    rpmLimit(a) {
      if (a.rpm_soft_limit > 0) return a.rpm_soft_limit;
      if (this.currentPool && this.currentPool.rpm_soft_limit_default > 0) return this.currentPool.rpm_soft_limit_default;
      if (a.learned_rpm_limit > 0) return a.learned_rpm_limit;
      return 0;
    },
    rpmLabel(a) {
      const lim = this.rpmLimit(a);
      const used = a.window_requests || 0;
      return `${used}/${lim > 0 ? lim : "∞"} RPM`;
    },
    rpmPercent(a) {
      const lim = this.rpmLimit(a);
      const used = a.window_requests || 0;
      if (lim <= 0) return used > 0 ? Math.min(100, used * 12) : 0;
      return Math.min(100, Math.round((used / lim) * 100));
    },
    cooldownLeft(a) {
      void this.nowTick;
      if (!a.cooldown_until) return 0;
      const t = new Date(a.cooldown_until).getTime();
      if (isNaN(t)) return 0;
      return Math.max(0, Math.floor((t - Date.now()) / 1000));
    },
    stateClass(a) {
      const s = a.state || "";
      if (s === "ACTIVE") return "st-active";
      if (s === "SOFT_RPM_PAUSED") return "st-soft";
      if (s.startsWith("COOLDOWN_")) return "st-cooldown";
      if (s === "INVALID") return "st-invalid";
      if (s === "DISABLED") return "st-disabled";
      if (s === "DRAINING") return "st-draining";
      return "";
    },
    stateDot(a) {
      const s = a.state || "";
      if (s === "ACTIVE") return "dot-ok";
      if (s === "SOFT_RPM_PAUSED" || s.startsWith("COOLDOWN_")) return "dot-warn";
      if (s === "INVALID") return "dot-err";
      if (s === "DRAINING") return "dot-info";
      return "dot-muted";
    },
    stateBadge(a) {
      const s = a.state || "";
      if (s === "ACTIVE") return "badge-ok";
      if (s === "SOFT_RPM_PAUSED" || s.startsWith("COOLDOWN_")) return "badge-warn";
      if (s === "INVALID") return "badge-err";
      if (s === "DRAINING") return "badge-info";
      return "badge-muted";
    },

    openAccountModal(a) {
      this.modals.accountError = "";
      if (a) {
        this.modals.accountEdit = a;
        this.modals.accountForm = {
          pool_id: a.pool_id, label: a.label, api_key: "",
          proxy_id: a.proxy_id || "", proxy_mode: a.proxy_mode || "strict",
          weight: a.weight || 1, rpm_soft_limit: a.rpm_soft_limit || 0,
        };
      } else {
        this.modals.accountEdit = null;
        this.modals.accountForm = {
          pool_id: this.poolId || "go", label: "", api_key: "",
          proxy_id: "", proxy_mode: "strict", weight: 1, rpm_soft_limit: 0,
        };
      }
      this.modals.account = true;
    },

    async saveAccount() {
      const f = this.modals.accountForm;
      this.modals.accountError = "";
      if (!this.modals.accountEdit && !String(f.api_key || "").trim()) {
        this.modals.accountError = "API Key обязателен";
        return;
      }
      this.modals.accountBusy = true;
      try {
        if (this.modals.accountEdit) {
          const body = {
            label: f.label, proxy_id: f.proxy_id || "", proxy_mode: f.proxy_mode,
            weight: Number(f.weight) || 1, rpm_soft_limit: Number(f.rpm_soft_limit) || 0,
          };
          if (String(f.api_key || "").trim()) body.api_key = f.api_key.trim();
          await this.api("/accounts/" + this.modals.accountEdit.id, { method: "PUT", body });
        } else {
          await this.api("/accounts", {
            method: "POST",
            body: {
              pool_id: f.pool_id, label: f.label, api_key: f.api_key.trim(),
              proxy_id: f.proxy_id || null, proxy_mode: f.proxy_mode,
              weight: Number(f.weight) || 1, rpm_soft_limit: Number(f.rpm_soft_limit) || 0,
            },
          });
        }
        this.modals.account = false;
        this.toast(this.t("saved"), "ok");
        await Promise.all([this.loadAccounts(), this.loadDashboard(true)]);
      } catch (e) {
        this.modals.accountError = e.message;
      } finally {
        this.modals.accountBusy = false;
      }
    },

    async deleteAccount(a) {
      if (!confirm(this.t("confirm_delete") + " " + a.label)) return;
      try {
        await this.api("/accounts/" + a.id, { method: "DELETE" });
        this.toast(this.t("delete") + ": " + a.label, "ok");
        await Promise.all([this.loadAccounts(), this.loadDashboard(true)]);
      } catch (e) { this.toast(e.message, "error"); }
    },

    async testAccount(a) {
      this.testState[a.id] = Object.assign({}, this.testState[a.id] || {}, { busy: true });
      try {
        const r = await this.api("/accounts/" + a.id + "/test", { method: "POST" });
        this.testState[a.id] = { busy: false, result: r };
        if (r && r.ok) this.toast(`${a.label}: OK · ${r.ttfb_ms} ms`, "ok");
        else this.toast(`${a.label}: ${(r && r.message) || "error"}`, "error");
        this.loadAccounts(true);
        this.loadDashboard(true);
      } catch (e) {
        this.testState[a.id] = { busy: false };
        this.toast(e.message, "error");
      }
    },

    async resetCooldown(a) {
      try {
        await this.api("/accounts/" + a.id + "/reset-cooldown", { method: "POST" });
        this.toast(this.t("reset") + ": " + a.label, "ok");
        await this.loadAccounts();
      } catch (e) { this.toast(e.message, "error"); }
    },

    async setAccountState(a, state) {
      try {
        await this.api("/accounts/" + a.id, { method: "PUT", body: { state } });
        this.toast(a.label + " → " + state, "ok");
        await this.loadAccounts();
      } catch (e) { this.toast(e.message, "error"); }
    },

    async submitBulkAccounts() {
      if (!String(this.modals.bulkText || "").trim()) return;
      this.modals.bulkBusy = true;
      try {
        const res = await this.api("/accounts/bulk", {
          method: "POST",
          body: { pool_id: this.modals.bulkPool || this.poolId, text: this.modals.bulkText },
        });
        this.modals.bulkResult = res;
        this.toast(`${this.t("added")}: ${res.created} · ${this.t("skipped")}: ${res.skipped}`, "ok");
        this.modals.bulkText = "";
        await Promise.all([this.loadAccounts(), this.loadDashboard(true)]);
      } catch (e) {
        this.toast(e.message, "error");
      } finally {
        this.modals.bulkBusy = false;
      }
    },

    // ---------- proxies ----------
    async loadProxies() {
      try {
        this.proxies = (await this.api("/proxies")) || [];
        this.proxiesError = "";
      } catch (e) {
        this.proxiesError = e.message;
      }
    },

    saveProxy: async function () {
      const f = this.modals.proxyForm;
      if (!String(f.uri || "").trim()) { this.toast("URI обязателен", "error"); return; }
      try {
        await this.api("/proxies", { method: "POST", body: { name: f.name || "", uri: f.uri.trim() } });
        this.modals.proxyAdd = false;
        this.toast(this.t("saved"), "ok");
        await this.loadProxies();
      } catch (e) { this.toast(e.message, "error"); }
    },

    async submitBulkProxies() {
      if (!String(this.modals.bulkProxyText || "").trim()) return;
      this.modals.bulkBusy = true;
      try {
        const res = await this.api("/proxies/bulk", { method: "POST", body: { text: this.modals.bulkProxyText } });
        this.modals.bulkProxyResult = res;
        this.toast(`${this.t("added")}: ${res.created} · ${this.t("skipped")}: ${res.skipped}`, "ok");
        this.modals.bulkProxyText = "";
        await this.loadProxies();
      } catch (e) {
        this.toast(e.message, "error");
      } finally {
        this.modals.bulkBusy = false;
      }
    },

    async testAllProxies() {
      this.proxiesTesting = true;
      try {
        const res = await this.api("/proxies/test-all", { method: "POST" });
        this.proxyResults = res && res.results ? res.results : [];
        const ok = this.proxyResults.filter((r) => r.ok).length;
        this.toast(`${this.t("test_all")}: ${ok}/${this.proxyResults.length} OK`, "ok");
        await this.loadProxies();
      } catch (e) {
        this.toast(e.message, "error");
      } finally {
        this.proxiesTesting = false;
      }
    },

    async deleteProxy(p) {
      if (!confirm(this.t("confirm_delete") + " " + p.name)) return;
      try {
        await this.api("/proxies/" + p.id, { method: "DELETE" });
        this.toast(this.t("delete") + ": " + p.name, "ok");
        await this.loadProxies();
      } catch (e) { this.toast(e.message, "error"); }
    },

    // ---------- sources (router pool) ----------
    async loadSources() {
      try {
        const pid = this.poolId || "go";
        this.sources = (await this.api("/pools/" + encodeURIComponent(pid) + "/sources")) || [];
        this.sourcesError = "";
      } catch (e) {
        this.sourcesError = e.message;
      }
    },

    async resetSource(s) {
      try {
        await this.api("/sources/" + s.id + "/reset", { method: "POST", body: {} });
        this.toast(this.t("src_reset") + ": " + s.name, "ok");
        await this.loadSources();
      } catch (e) { this.toast(e.message, "error"); }
    },

    async toggleSource(s) {
      try {
        await this.api("/sources/" + s.id, { method: "PUT", body: { enabled: !s.enabled } });
        await this.loadSources();
      } catch (e) { this.toast(e.message, "error"); }
    },

    sourceModels(s) {
      return Object.keys((s && s.model_map) || {});
    },

    // ---------- Google AI Studio (веб-сессия без API-ключа) ----------
    async loadGStudio() {
      try {
        this.gstudio.status = await this.api("/aistudio/status");
        this.gstudio.error = "";
      } catch (e) {
        this.gstudio.error = e.message;
      }
    },

    async connectGStudio() {
      const input = String(this.gstudio.input || "").trim();
      if (!input || this.gstudio.busy) return;
      this.gstudio.busy = true;
      this.gstudio.error = "";
      this.gstudio.message = "";
      try {
        const res = await this.api("/aistudio/connect", { method: "POST", body: { input } });
        this.gstudio.status = res && res.status;
        this.gstudio.input = "";
        this.gstudio.message = this.t("gstudio_connect_ok") + (res && res.opencode_message ? " · " + res.opencode_message : "");
        this.toast(this.t("gstudio_connect_ok"), "ok");
        await this.loadSources();
      } catch (e) {
        this.gstudio.error = e.message;
      } finally {
        this.gstudio.busy = false;
      }
    },

    async refreshGStudio() {
      if (this.gstudio.busy) return;
      this.gstudio.busy = true;
      this.gstudio.error = "";
      this.gstudio.message = "";
      try {
        const res = await this.api("/aistudio/refresh", { method: "POST", body: {} });
        this.gstudio.status = res && res.status;
        this.gstudio.message = this.t("gstudio_refreshed") + (res && res.opencode_message ? " · " + res.opencode_message : "");
        this.toast(this.t("gstudio_refreshed"), "ok");
        await this.loadSources();
      } catch (e) {
        this.gstudio.error = e.message;
      } finally {
        this.gstudio.busy = false;
      }
    },

    async disconnectGStudio() {
      if (this.gstudio.busy) return;
      this.gstudio.busy = true;
      this.gstudio.error = "";
      this.gstudio.message = "";
      try {
        const res = await this.api("/aistudio/disconnect", { method: "POST", body: {} });
        this.gstudio.status = res && res.status;
        this.gstudio.message = this.t("gstudio_disconnected");
        this.toast(this.t("gstudio_disconnected"), "ok");
        await this.loadSources();
      } catch (e) {
        this.gstudio.error = e.message;
      } finally {
        this.gstudio.busy = false;
      }
    },

    // ---------- AI Studio (встроенный чат) ----------
    async loadStudio() {
      try {
        const res = await this.api("/playground/models");
        this.studio.models = (res && res.models) || [];
        this.studio.poolName = (res && res.pool_name) || "";
        if (!this.studio.model || !this.studio.models.includes(this.studio.model)) {
          this.studio.model = this.studio.models[0] || "";
        }
        this.studio.error = "";
      } catch (e) {
        this.studio.error = e.message;
      }
    },

    clearStudio() {
      if (this.studio.busy) return;
      this.studio.messages = [];
      this.studio.error = "";
    },

    async sendStudio() {
      const text = String(this.studio.input || "").trim();
      if (!text || this.studio.busy) return;
      if (!this.studio.model) { this.studio.error = this.t("studio_no_models"); return; }
      const history = [];
      for (const m of this.studio.messages) {
        if (m.role === "user" || m.role === "assistant") {
          if (m.content) history.push({ role: m.role, content: m.content });
        }
      }
      history.push({ role: "user", content: text });
      this.studio.messages.push({ role: "user", content: text });
      this.studio.input = "";
      this.studio.busy = true;
      this.studio.error = "";
      try {
        const res = await this.api("/playground/chat", {
          method: "POST",
          body: { model: this.studio.model, messages: history },
        });
        this.studio.messages.push({
          role: "assistant",
          content: res.content || "",
          reasoning: res.reasoning || "",
          model: res.raw_model || this.studio.model,
          elapsed: res.elapsed_ms || 0,
        });
      } catch (e) {
        this.studio.error = e.message;
      } finally {
        this.studio.busy = false;
      }
    },

    // ---------- sing-box ----------
    async loadSingbox() {
      try {
        const st = await this.api("/singbox/status");
        this.singbox = st;
        if (st && st.flavor) this.singboxFlavor = st.flavor;
      } catch (e) { /* статус не критичен */ }
    },

    async setSingboxFlavor() {
      try {
        await this.api("/settings", { method: "PUT", body: { singbox_flavor: this.singboxFlavor } });
        this.toast(this.t("core_flavor") + ": " + this.singboxFlavor, "ok");
        await this.loadSingbox();
      } catch (e) { this.toast(e.message, "error"); }
    },

    async singboxAction(action) {
      this.singboxBusy = true;
      try {
        const st = await this.api("/singbox/" + action, { method: "POST", body: {} });
        if (st && st.running !== undefined) this.singbox = st;
        this.toast("sing-box: " + action + " OK", "ok");
        await this.loadSingbox();
      } catch (e) {
        this.toast(e.message, "error");
      } finally {
        this.singboxBusy = false;
      }
    },

    async installSingbox(flavorOverride) {
      if (this.singboxInstalling) return;
      this.singboxInstalling = true;
      this.singboxProgress = 0;
      this.singboxStage = this.t("installing");
      try {
        const body = {};
        const fl = flavorOverride || this.singboxFlavor;
        if (fl) body.flavor = fl;
        await this.streamFetch("/singbox/install", { method: "POST", body }, (ev) => {
          if (ev.percent != null) this.singboxProgress = ev.percent;
          if (ev.message) this.singboxStage = ev.message;
          else if (ev.stage) this.singboxStage = ev.stage;
          if (ev.stage === "error") this.toast(ev.message || "install error", "error");
        });
        if (this.singboxProgress >= 100) this.toast(this.t("singbox_title") + ": OK", "ok");
        await Promise.all([this.loadSingbox(), this.loadProxies()]);
      } catch (e) {
        this.toast(e.message, "error");
      } finally {
        this.singboxInstalling = false;
      }
    },

    // ---------- opencode ----------
    async detectOpencode() {
      this.opencode.busy = true;
      this.opencode.error = "";
      try {
        const det = await this.api("/opencode/detect");
        this.opencode.detect = det;
        const files = (det && det.files) || [];
        const existing = files.filter((f) => f.exists);
        if (existing.length) {
          if (!this.opencode.path || !existing.some((f) => f.path === this.opencode.path)) {
            this.opencode.path = existing[0].path;
          }
          await this.previewOpencode();
        } else {
          this.opencode.path = (det && det.recommended_path) || "";
        }
      } catch (e) {
        this.opencode.error = e.message;
      } finally {
        this.opencode.busy = false;
      }
    },

    async previewOpencode() {
      if (!this.opencode.path) return;
      this.opencode.busy = true;
      this.opencode.error = "";
      try {
        const res = await this.api("/opencode/sync", {
          method: "POST",
          body: { path: this.opencode.path, dry_run: true, pool_id: this.opencode.poolId || this.poolId || "go" },
        });
        this.opencode.result = res;
        this.opencode.diff = (res && res.diff) || "";
      } catch (e) {
        this.opencode.error = e.message;
      } finally {
        this.opencode.busy = false;
      }
    },

    async applyOpencode() {
      if (!this.opencode.path) return;
      if (!confirm(this.t("apply_patch") + ": " + this.opencode.path + "?")) return;
      this.opencode.busy = true;
      this.opencode.error = "";
      try {
        const res = await this.api("/opencode/sync", {
          method: "POST",
          body: { path: this.opencode.path, dry_run: false, pool_id: this.opencode.poolId || this.poolId || "go" },
        });
        this.opencode.result = res;
        this.opencode.diff = (res && res.diff) || "";
        this.toast(this.t("patch_changed") + (res.backup_path ? " · " + this.t("backup_created") + ": " + res.backup_path : ""), "ok");
        await this.loadBackups();
      } catch (e) {
        this.opencode.error = e.message;
        this.toast(e.message, "error");
      } finally {
        this.opencode.busy = false;
      }
    },

    async rollbackOpencode() {
      if (!this.opencode.path) return;
      if (!confirm(this.t("rollback") + ": " + this.opencode.path + "?")) return;
      this.opencode.busy = true;
      try {
        await this.api("/opencode/rollback", { method: "POST", body: { path: this.opencode.path } });
        this.toast(this.t("rollback") + ": OK", "ok");
        this.opencode.diff = "";
        this.opencode.result = null;
        await Promise.all([this.loadBackups(), this.previewOpencode()]);
      } catch (e) {
        this.toast(e.message, "error");
      } finally {
        this.opencode.busy = false;
      }
    },

    async loadBackups() {
      if (!this.opencode.path) return;
      try {
        this.opencode.backups = (await this.api("/opencode/backups?path=" + encodeURIComponent(this.opencode.path))) || [];
      } catch (e) { this.opencode.backups = []; }
    },

    async restoreBackup(bp) {
      if (!confirm(this.t("restore") + ": " + bp + "?")) return;
      this.opencode.busy = true;
      try {
        await this.api("/opencode/rollback", { method: "POST", body: { path: this.opencode.path, backup_path: bp } });
        this.toast(this.t("restore") + ": OK", "ok");
        await this.loadBackups();
        await this.previewOpencode();
      } catch (e) {
        this.toast(e.message, "error");
      } finally {
        this.opencode.busy = false;
      }
    },

    async checkDrift(silent) {
      if (!silent) this.opencode.driftLoading = true;
      try {
        this.opencode.drift = await this.api("/opencode/drift?pool_id=" + encodeURIComponent(this.poolId || "go"));
      } catch (e) {
        if (!silent) this.toast(e.message, "error");
      } finally {
        this.opencode.driftLoading = false;
      }
    },

    driftSummary() {
      const d = this.opencode.drift;
      if (!d) return "";
      const add = (d.added || []).join(", ") || "—";
      const rem = (d.removed || []).join(", ") || "—";
      return `${this.t("added")}: ${add} · ${this.t("removed")}: ${rem}`;
    },

    // ---------- logs ----------
    async loadLogs(reset) {
      this.logsLoading = true;
      try {
        const limit = 100;
        const offset = reset ? 0 : this.logs.length;
        let q = `?limit=${limit}&offset=${offset}`;
        if (this.logFilterPool) q += "&pool_id=" + encodeURIComponent(this.logFilterPool);
        if (this.logFilterStatus === "400" || this.logFilterStatus === "500") {
          q += "&min_status=" + this.logFilterStatus;
        }
        const res = await this.api("/logs" + q);
        let items = (res && res.items) || [];
        if (this.logFilterStatus === "200") items = items.filter((l) => (l.http_status || 0) < 400);
        if (reset) this.logs = items; else this.logs = this.logs.concat(items);
        this.logsTotal = (res && res.total) || 0;
        this.logsError = "";
      } catch (e) {
        this.logsError = e.message;
        if (reset) this.toast(e.message, "error");
      } finally {
        this.logsLoading = false;
      }
    },

    // ---------- settings ----------
    async loadSettings(initial) {
      try {
        const s = await this.api("/settings");
        this.settings = s || {};
        const f = {};
        for (const k of [
          "language", "theme", "listen_port", "auto_port_fallback", "use_utls_chrome",
          "notifications_enabled", "autostart_enabled", "dual_auth_headers", "hedge_models",
          "first_run_done", "singbox_flavor",
        ]) {
          f[k] = this.settings[k] != null ? String(this.settings[k]) : "";
        }
        f.language = f.language || "ru";
        f.theme = f.theme || "dark";
        f.github_token = "";
        f.admin_password = "";
        this.settingsForm = f;
        if (f.singbox_flavor) this.singboxFlavor = f.singbox_flavor;
        if (initial) {
          this.lang = f.language === "en" ? "en" : "ru";
          this.theme = f.theme === "light" ? "light" : "dark";
          this.applyLangLocal();
          this.applyThemeLocal();
        }
      } catch (e) {
        if (!initial) throw e;
      }
    },

    async saveSettings() {
      this.settingsSaving = true;
      this.settingsSaved = false;
      try {
        const f = this.settingsForm;
        const body = {
          language: f.language, theme: f.theme, listen_port: String(f.listen_port || "18080"),
          auto_port_fallback: f.auto_port_fallback === "1" ? "1" : "0",
          use_utls_chrome: f.use_utls_chrome === "1" ? "1" : "0",
          notifications_enabled: f.notifications_enabled === "1" ? "1" : "0",
          autostart_enabled: f.autostart_enabled === "1" ? "1" : "0",
          dual_auth_headers: f.dual_auth_headers === "1" ? "1" : "0",
          hedge_models: f.hedge_models || "",
          singbox_flavor: this.singboxFlavor || "official",
        };
        if (String(f.github_token || "").trim()) body.github_token = f.github_token.trim();
        if (String(f.admin_password || "").trim()) body.admin_password = f.admin_password.trim();
        await this.api("/settings", { method: "PUT", body });
        this.settingsSaved = true;
        this.toast(this.t("saved"), "ok");
        setTimeout(() => { this.settingsSaved = false; }, 2500);
        await this.loadSettings(false);
      } catch (e) {
        this.toast(e.message, "error");
      } finally {
        this.settingsSaving = false;
      }
    },

    // ---------- backup / diagnostics ----------
    async exportBackup() {
      if (this.modals.backupPassword.length < 8) return;
      this.modals.backupBusy = true;
      try {
        const headers = { "Content-Type": "application/json" };
        if (this.authToken) headers["X-Admin-Token"] = this.authToken;
        const res = await fetch("/api/v1/backup/export", {
          method: "POST", credentials: "same-origin", headers,
          body: JSON.stringify({ password: this.modals.backupPassword }),
        });
        if (res.status === 401) { this.showPasswordModal = true; throw new Error(this.t("auth_required")); }
        if (!res.ok) {
          let m = "HTTP " + res.status;
          try { const j = await res.json(); m = (j.error && j.error.message) || m; } catch (e) {}
          throw new Error(m);
        }
        const blob = await res.blob();
        let name = "ocpool-backup.ocpool-backup";
        const cd = res.headers.get("content-disposition") || "";
        const m = cd.match(/filename="?([^";]+)"?/);
        if (m) name = m[1];
        this.downloadBlob(blob, name);
        this.modals.backupExport = false;
        this.toast(this.t("export_backup") + ": OK", "ok");
      } catch (e) {
        this.toast(e.message, "error");
      } finally {
        this.modals.backupBusy = false;
      }
    },

    async importBackup() {
      if (!this.modals.backupFile || !this.modals.backupPassword) return;
      this.modals.backupBusy = true;
      this.modals.backupError = "";
      try {
        const fd = new FormData();
        fd.append("file", this.modals.backupFile);
        fd.append("password", this.modals.backupPassword);
        const headers = {};
        if (this.authToken) headers["X-Admin-Token"] = this.authToken;
        const res = await fetch("/api/v1/backup/import", {
          method: "POST", credentials: "same-origin", headers, body: fd,
        });
        if (res.status === 401) { this.showPasswordModal = true; throw new Error(this.t("auth_required")); }
        const data = await res.json().catch(() => null);
        if (!res.ok) throw new Error((data && data.error && data.error.message) || ("HTTP " + res.status));
        this.modals.backupResult = data;
        this.toast(this.t("import_backup") + ": OK", "ok");
        await Promise.all([this.loadPools(), this.loadAccounts(), this.loadProxies(), this.loadDashboard(true)]);
      } catch (e) {
        this.modals.backupError = e.message;
      } finally {
        this.modals.backupBusy = false;
      }
    },

    async downloadDiagnostics() {
      try {
        const headers = {};
        if (this.authToken) headers["X-Admin-Token"] = this.authToken;
        const res = await fetch("/api/v1/diagnostics/bundle", { credentials: "same-origin", headers });
        if (res.status === 401) { this.showPasswordModal = true; return; }
        if (!res.ok) throw new Error("HTTP " + res.status);
        const blob = await res.blob();
        this.downloadBlob(blob, "ocpool-diagnostics.zip");
        this.toast(this.t("download_diag") + ": OK", "ok");
      } catch (e) { this.toast(e.message, "error"); }
    },

    downloadBlob(blob, name) {
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = name;
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 5000);
    },

    // ---------- updates ----------
    async checkUpdate() {
      this.update.checking = true;
      this.update.error = "";
      try {
        this.update.info = await this.api("/update/check");
        if (this.update.info && !this.update.info.update_available) {
          this.toast(this.t("up_to_date") + " (" + (this.version.version || "") + ")", "ok");
        }
      } catch (e) {
        this.update.error = e.message;
        this.toast(e.message, "error");
      } finally {
        this.update.checking = false;
      }
    },

    async applyUpdate() {
      if (!this.update.info || !this.update.info.update_available || this.update.applying) return;
      if (!confirm(this.t("update_now") + " → " + this.update.info.latest_version + "?")) return;
      this.update.applying = true;
      this.update.progress = 0;
      this.update.stage = "";
      this.update.error = "";
      try {
        await this.streamFetch("/update/apply", { method: "POST", body: {} }, (ev) => {
          if (ev.percent != null) this.update.progress = ev.percent;
          if (ev.message) this.update.stage = ev.message;
          else if (ev.stage) this.update.stage = ev.stage;
          if (ev.stage === "error") this.update.error = ev.message || "error";
        });
        this.update.stage = this.t("updating_restart") || "Перезапуск…";
        this.waitForRestart();
      } catch (e) {
        this.update.error = e.message;
        this.update.applying = false;
        this.toast(e.message, "error");
      }
    },

    waitForRestart() {
      let tries = 0;
      if (this.pollTimer) clearInterval(this.pollTimer);
      this.pollTimer = setInterval(async () => {
        tries++;
        try {
          const v = await this.api("/version");
          if (v && this.update.info && v.version === this.update.info.latest_version) {
            clearInterval(this.pollTimer);
            this.update.applying = false;
            this.update.info = null;
            location.reload();
            return;
          }
        } catch (e) {}
        if (tries > 30) {
          clearInterval(this.pollTimer);
          this.update.applying = false;
          this.toast(this.t("update_timeout") || "Сервер не перезапустился — проверьте вручную", "error");
        }
      }, 2000);
    },

    // ---------- auth ----------
    async submitPassword() {
      this.passwordError = "";
      try {
        const res = await fetch("/api/v1/auth/login", {
          method: "POST", credentials: "same-origin",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ password: this.passwordInput }),
        });
        const data = await res.json().catch(() => null);
        if (!res.ok) throw new Error((data && data.error && data.error.message) || ("HTTP " + res.status));
        this.authToken = (data && data.token) || "";
        sessionStorage.setItem("ocpool_admin_token", this.authToken);
        this.showPasswordModal = false;
        this.passwordInput = "";
        this.connectSSE();
        await this.initDataAfterAuth();
        this.toast(this.t("sign_in") + ": OK", "ok");
      } catch (e) {
        this.passwordError = e.message;
      }
    },

    async initDataAfterAuth() {
      await this.loadSettings(true);
      await this.loadPools();
      await Promise.all([
        this.loadDashboard(), this.loadAccounts(), this.loadProxies(), this.loadSingbox(),
      ]);
    },

    // ---------- wizard ----------
    wizardStepTitle() { return this.t("wiz_title_" + this.wizard.step); },

    wizardNeedsCore() {
      const text = (this.wizard.proxyText || "").toLowerCase();
      const lines = text.split("\n").map((l) => l.trim()).filter(Boolean);
      return lines.some((l) => /^(vless|vmess|trojan|ss|hy2|hysteria2|tuic|wg|awg|masque):\/\//.test(l));
    },

    async wizardInstallCore() {
      this.singboxFlavor = this.wizard.flavor || "official";
      try { await this.api("/settings", { method: "PUT", body: { singbox_flavor: this.singboxFlavor } }); } catch (e) {}
      await this.installSingbox(this.singboxFlavor);
    },

    async wizardDiff() {
      if (!this.opencode.path) return;
      const poolId = (this.wizard.pools[0]) || "go";
      this.opencode.poolId = poolId;
      try {
        const res = await this.api("/opencode/sync", {
          method: "POST",
          body: { path: this.opencode.path, dry_run: true, pool_id: poolId },
        });
        this.opencode.result = res;
        this.opencode.diff = (res && res.diff) || "";
      } catch (e) {
        this.wizard.error = e.message;
      }
    },

    async wizardNext() {
      this.wizard.error = "";
      if (this.wizard.step === 1) {
        if (!this.wizard.pools.length) { this.wizard.error = this.t("wiz_step1_pools"); return; }
        if (!String(this.wizard.keysText || "").trim()) { this.wizard.error = this.t("wiz_step1_keys"); return; }
        this.wizard.busy = true;
        try {
          for (const poolId of this.wizard.pools) {
            await this.api("/accounts/bulk", { method: "POST", body: { pool_id: poolId, text: this.wizard.keysText } });
          }
          await this.loadAccounts();
          this.wizard.step = 2;
        } catch (e) {
          this.wizard.error = e.message;
        } finally {
          this.wizard.busy = false;
        }
        return;
      }
      if (this.wizard.step === 2) {
        this.wizard.busy = true;
        try {
          if (this.wizard.ipMode === "proxy" && String(this.wizard.proxyText || "").trim()) {
            const res = await this.api("/proxies/bulk", { method: "POST", body: { text: this.wizard.proxyText } });
            if (this.wizardNeedsCore() && !(this.singbox && this.singbox.installed)) {
              this.wizard.error = this.t("wiz_core_needed") + " — " + this.t("install_core_now");
              await this.loadProxies();
              this.wizard.busy = false;
              return;
            }
            void res;
            await this.loadProxies();
          }
          this.wizard.step = 3;
          if (!this.opencode.detect) await this.detectOpencode();
          if (this.opencode.path) await this.wizardDiff();
        } catch (e) {
          this.wizard.error = e.message;
        } finally {
          this.wizard.busy = false;
        }
      }
    },

    async wizardFinish() {
      if (!this.wizard.agree) return;
      this.wizard.error = "";
      this.wizard.busy = true;
      try {
        if (this.opencode.path) {
          this.opencode.poolId = this.wizard.pools[0] || "go";
          await this.api("/opencode/sync", {
            method: "POST",
            body: { path: this.opencode.path, dry_run: false, pool_id: this.opencode.poolId },
          });
        }
        await this.api("/settings", { method: "PUT", body: { first_run_done: "1" } });
        this.settings.first_run_done = "1";
        this.wizard.open = false;
        this.toast(this.t("apply_and_start") + ": OK", "ok");
        await Promise.all([this.loadSettings(false), this.loadPools(), this.loadAccounts(), this.loadDashboard(true), this.loadProxies()]);
      } catch (e) {
        this.wizard.error = e.message;
      } finally {
        this.wizard.busy = false;
      }
    },

    async skipWizard() {
      try { await this.api("/settings", { method: "PUT", body: { first_run_done: "1" } }); } catch (e) {}
      this.settings.first_run_done = "1";
      this.wizard.open = false;
    },
  };
}

window.app = app;
