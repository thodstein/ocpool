---
name: windows-zero-touch
description: "Правила pure-Go Windows-интеграции OCPool без CGO: разделение *_windows.go/*_other.go, DPAPI, Named Mutex, Job Object, автозапуск в реестре, Toast, WM_POWERBROADCAST и восстановление после сна, Port Conflict Guard, go-winres, сборка windowsgui/console и атомарное самообновление exe. Применять для internal/tray, платформенного кода, установщика-обновлятора и жизненного цикла процессов."
---

# windows-zero-touch — бесшовная Windows-интеграция

Навык обязателен для `internal/tray`, `internal/updater`, платформенных файлов `internal/**/*_windows.go`,
жизненного цикла sing-box и самообновления. Цель: «запустил и забыл» — один exe, без установщика, без
окон, с автолечением после сна, падений и обновлений. Целевая ОС — Windows 10/11 x64; ядро кроссплатформенное
(тесты и Linux CI), поэтому весь Win32-специфичный код изолируется build-тегами.

## 1. Разделение платформенного кода (P0)

- Windows-файл: `foo_windows.go` с первой строкой `//go:build windows` (и старым `// +build windows`
  для совместимости не нужен на Go 1.23+, достаточно одного `//go:build`).
- Заглушка для остальных ОС: `foo_other.go` с `//go:build !windows`.
- Общий код зависит от интерфейса/функций, объявленных одинаково в обоих файлах; никаких импортов
  `golang.org/x/sys/windows`, `syscall` с Windows-константами в общем (`foo.go`) файле.
- Существующий образец: `internal/crypto/dpapi_windows.go` + `internal/crypto/dpapi_other.go`. Новый
  платформенный код повторяет этот стиль (lazy-DLL, `unsafe.Slice`, обязательный `LocalFree`).
- Проверка кроссплатформенной компиляции обязательна (раздел «Команды проверки»): `GOOS=linux go build ./...`.

Каталог `internal/tray` (создаётся в Фазе 6) обязан иметь как минимум:

```text
internal/tray/
  tray.go              # общий интерфейс Tray, Notifier, PowerWatcher, SingleInstance
  instance_windows.go  # Named Mutex
  instance_other.go    # no-op реализация для Linux/macOS
  job_windows.go       # Job Object для дочерних процессов
  job_other.go
  autostart_windows.go # HKCU Run
  autostart_other.go
  toast_windows.go     # encoded powershell toast + антиспам
  toast_other.go
  power_windows.go     # WM_POWERBROADCAST + детектор скачка часов
  power_other.go
```

## 2. DPAPI и хранение секретов

Уже реализовано в `internal/crypto/dpapi_windows.go`: `CryptProtectData`/`CryptUnprotectData`
(`crypt32.dll`), entropy `OCPool-master-key-v1`, флаг `CRYPTPROTECT_UI_FORBIDDEN=0x1`,
`LocalFree` для выходного блоба. Правила:

- Мастер-ключ — 32 случайных байта (`crypto/rand`), хранится в `data/master.key.dpapi`
  (константа `config.MasterKeyFileName`), права файла 0600; запись атомарная (`tmp -> Sync -> Rename`).
- Поверх мастер-ключа — AES-256-GCM для всех секретов БД (`crypto.Cipher`, nonce 12 байт).
- На не-Windows `dpapi_other.go` — прозрачный passthrough только для тестов/Linux CI; в проде
  не-Windows не является целевой ОС, но и не должен ломать сборку.
- Запрещено логировать DPAPI-блобы, мастер-ключ, открытые API-ключи и URI прокси; для вывода —
  `crypto.MaskSecret`.

## 3. Single Instance: Named Mutex

Имя строго `Local\OCPool_SingleInstance_v1` (сессионный namespace `Local\`, без прав администратора).
Повторный запуск не должен создавать второй сервер: он сигналит первому открыть UI и завершается.

```go
//go:build windows

package tray

import (
    "syscall"
    "unsafe"
)

const (
    mutexName          = `Local\OCPool_SingleInstance_v1`
    errAlreadyExists   = 183 // ERROR_ALREADY_EXISTS
)

var (
    modKernel32      = syscall.NewLazyDLL("kernel32.dll")
    procCreateMutexW = modKernel32.NewProc("CreateMutexW")
    procCloseHandle  = modKernel32.NewProc("CloseHandle")
)

type SingleInstance struct{ handle syscall.Handle }

// AcquireSingleInstance возвращает (inst, true, nil), если экземпляр первый.
// Если мьютекс уже существует — (nil, false, nil): вызывающий открывает UI и выходит.
func AcquireSingleInstance() (*SingleInstance, bool, error) {
    name, err := syscall.UTF16PtrFromString(mutexName)
    if err != nil {
        return nil, false, err
    }
    h, _, callErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
    if h == 0 {
        return nil, false, callErr.(syscall.Errno)
    }
    if errno, ok := callErr.(syscall.Errno); ok && errno == errAlreadyExists {
        // Хэндл на существующий мьютекс валиден, но владеть им не нужно.
        _, _, _ = procCloseHandle.Call(h)
        return nil, false, nil
    }
    return &SingleInstance{handle: syscall.Handle(h)}, true, nil
}

func (s *SingleInstance) Release() {
    if s != nil && s.handle != 0 {
        _, _, _ = procCloseHandle.Call(uintptr(s.handle))
        s.handle = 0
    }
}
```

Поведение второго экземпляра: найти порт из `data/runtime.json`, открыть
`http://127.0.0.1:<port>/` через `windows.ShellExecute`/`rundll32 url.dll,FileProtocolHandler`,
затем немедленно выйти с кодом 0. Если `runtime.json` нет (первый ещё не поднялся) — подождать до ~5 c
и опросить файл/порт.

## 4. Job Object: гарантированное убийство sing-box

Дочерний `sing-box.exe` обязан умирать вместе с OCPool даже при `taskkill /F /IM ocpool.exe`
(когда отложенные функции не выполняются). Механизм — Job Object с
`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`: когда последний хэндл джоба закрывается (в т.ч. при смерти
процесса), Windows убивает все процессы джоба.

```go
//go:build windows

package tray

import (
    "syscall"
    "unsafe"
)

const (
    jobObjectExtendedLimitInformation = 9
    jobObjectLimitKillOnJobClose      = 0x00002000
    processSetQuota                   = 0x0100
    processTerminate                  = 0x0001
)

type jobObjectBasicLimitInformation struct {
    PerProcessUserTimeLimit int64
    PerJobUserTimeLimit     int64
    LimitFlags              uint32
    MinimumWorkingSetSize   uintptr
    MaximumWorkingSetSize   uintptr
    ActiveProcessLimit      uint32
    Affinity                uintptr
    PriorityClass           uint32
    SchedulingClass         uint32
}

type ioCounters struct {
    ReadOperationCount  uint64
    WriteOperationCount uint64
    OtherOperationCount uint64
    ReadTransferCount   uint64
    WriteTransferCount  uint64
    OtherTransferCount  uint64
}

type jobObjectExtendedLimitInformation struct {
    BasicLimitInformation jobObjectBasicLimitInformation
    IoInfo                ioCounters
    ProcessMemoryLimit    uintptr
    JobMemoryLimit        uintptr
    PeakProcessMemoryUsed uintptr
    PeakJobMemoryUsed     uintptr
}

var (
    procCreateJobObjectW        = modKernel32.NewProc("CreateJobObjectW")
    procSetInformationJobObject = modKernel32.NewProc("SetInformationJobObject")
    procAssignProcessToJobObject = modKernel32.NewProc("AssignProcessToJobObject")
    procOpenProcess             = modKernel32.NewProc("OpenProcess")
)

// NewKillOnCloseJob создаёт джоб, который убьёт все назначенные процессы при закрытии хэндла.
func NewKillOnCloseJob() (syscall.Handle, error) {
    h, _, err := procCreateJobObjectW.Call(0, 0)
    if h == 0 {
        return 0, err.(syscall.Errno)
    }
    info := jobObjectExtendedLimitInformation{}
    info.BasicLimitInformation.LimitFlags = jobObjectLimitKillOnJobClose
    r, _, callErr := procSetInformationJobObject.Call(
        h,
        jobObjectExtendedLimitInformation,
        uintptr(unsafe.Pointer(&info)),
        uint32(unsafe.Sizeof(info)),
    )
    if r == 0 {
        _, _, _ = procCloseHandle.Call(h)
        return 0, callErr.(syscall.Errno)
    }
    return syscall.Handle(h), nil
}

// AssignPID назначает уже запущенный процесс в джоб.
func AssignPID(job syscall.Handle, pid uint32) error {
    ph, _, err := procOpenProcess.Call(processSetQuota|processTerminate, 0, uintptr(pid))
    if ph == 0 {
        return err.(syscall.Errno)
    }
    defer procCloseHandle.Call(ph)
    r, _, callErr := procAssignProcessToJobObject.Call(uintptr(job), ph)
    if r == 0 {
        return callErr.(syscall.Errno)
    }
    return nil
}
```

Запуск sidecar через `os/exec`:

```go
cmd := exec.Command(exePath, args...)
cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
if err := cmd.Start(); err != nil { return err }
if err := tray.AssignPID(job, uint32(cmd.Process.Pid)); err != nil {
    _ = cmd.Process.Kill()
    return fmt.Errorf("assign sing-box to job: %w", err)
}
```

Строгий вариант без гонки между `Start` и `Assign` — `CreateProcessW` с `CREATE_SUSPENDED`
(`0x4`), назначение в джоб и `ResumeThread`; для `os/exec` допустим показанный выше путь (окно гонки
минимально, процесс ещё не начал работу). Один джоб на все дочерние процессы OCPool (sing-box; при
необходимости — обновлятор). Хэндл джоба живёт до конца процесса; при самообновлении sing-box
останавливается явно до замены exe (раздел 9).

## 5. Автозапуск

Реестр: `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, значение `OCPool` =
`"C:\path\ocpool.exe" --minimized`. Использовать `golang.org/x/sys/windows/registry` (уже в зависимостях):

```go
//go:build windows

package tray

import (
    "os"
    "path/filepath"

    "golang.org/x/sys/windows/registry"
)

const runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
const runValueName = "OCPool"

func SetAutostart(enable bool) error {
    k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE|registry.SET_VALUE)
    if err != nil {
        return err
    }
    defer k.Close()

    if !enable {
        if err := k.DeleteValue(runValueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
            return err
        }
        return nil
    }
    exe, err := os.Executable()
    if err != nil {
        return err
    }
    if exe, err = filepath.EvalSymlinks(exe); err != nil {
        return err
    }
    // Кавычки обязательны: путь может содержать пробелы ("D:\OpenCode Free Pool\...").
    return k.SetStringValue(runValueName, `"`+exe+`" --minimized`)
}
```

- Тумблер автозапуска в трее и в настройках синхронизирован с настройкой `autostart_enabled`.
- `--minimized` означает старт в трей без открытия окна браузера; без флага первый запуск может открыть UI.
- Запись только в HKCU (не требует elevation). HKLM и планировщик задач не используются.

## 6. Toast-уведомления и антиспам

- Реализация по умолчанию: вшитый `references/toast.ps1` через `embed.FS`, кодирование всего скрипта в
  UTF-16LE base64 и запуск `powershell.exe -NoProfile -NonInteractive -WindowStyle Hidden -EncodedCommand ...`.
- Заголовок/текст передаются через переменные окружения дочернего процесса
  (`OCPOOL_TOAST_TITLE/MESSAGE/TAG`), а не через командную строку (без утечки в список процессов и без
  проблем с кавычками).
- Скрипт уже содержит XML-экранирование (`SecurityElement.Escape`) и мягкий фолбэк (выход 0 без модальных
  окон). Не заменять на `msg.exe`/`MessageBox` для фоновых событий.

Антиспам — на стороне Go (пример структуры):

```go
type Notifier struct {
    mu       sync.Mutex
    last     map[string]time.Time
    minGap   time.Duration // например 10 * time.Minute для одного ключа дедупа
    enabled  func() bool   // настройка notifications_enabled
}

// Notify показывает Toast не чаще minGap для того же dedupeKey.
// Важные события (INVALID-ключ, полное истощение пула, готовность обновления)
// используют уникальный dedupeKey на инцидент; ручной тест уведомления — key "test".
func (n *Notifier) Notify(dedupeKey, title, msg string) {
    if n == nil || n.enabled == nil || !n.enabled() {
        return
    }
    n.mu.Lock()
    if last, ok := n.last[dedupeKey]; ok && time.Since(last) < n.minGap {
        n.mu.Unlock()
        return
    }
    n.last[dedupeKey] = time.Now()
    n.mu.Unlock()
    go n.show(title, msg, dedupeKey) // запуск powershell не блокирует горячий путь
}
```

Политика показа (ТЗ): только `401/403 INVALID` (один раз на ключ до вмешательства), полное истощение
пула, выход нового релиза/готовность обновления, критическая ошибка sing-box. Не спамить на каждый 429.

## 7. Сон/пробуждение: WM_POWERBROADCAST + детектор скачка часов

Нужны оба механизма: сообщение надёжно приходит не во всех сценариях Modern Standby, а скачок времени
ловит заморозку горутин.

### 7.1 Скрытое message-only окно

```go
//go:build windows

package tray

const (
    wmPowerBroadcast          = 0x0218
    pbtApmResumeAutomatic     = 0x0012
    hwndMessage        = ^uintptr(2) // (HWND)-3
)

// Запускается в отдельной горутине с LockOSThread: регистрирует класс,
// создаёт message-only окно и крутит GetMessage/DispatchMessage.
func runPowerWindow(resume chan<- struct{}) {
    runtime.LockOSThread()
    defer runtime.UnlockOSThread()

    className, _ := syscall.UTF16PtrFromString("OCPoolPowerMsgWindow")
    // WNDCLASSEXW заполняется полностью (cbSize, lpfnWndProc = package-level callback,
    // hInstance из GetModuleHandleW). Callback обязан быть сохранён в package-level
    // переменной, чтобы GC не унёс замыкание.
    // ... RegisterClassExW -> CreateWindowExW(0, className, ..., hwndMessage, ...) ...
    // В WndProc:
    //   if msg == wmPowerBroadcast && wParam == pbtApmResumeAutomatic {
    //       select { case resume <- struct{}{}: default: }
    //       return 1
    //   }
    //   return DefWindowProcW(hwnd, msg, wParam, lParam)
    // Цикл GetMessageW(&msg, 0, 0, 0) != 0 -> TranslateMessage -> DispatchMessageW.
}
```

Детали реализации: использовать `user32.dll` (`RegisterClassExW`, `CreateWindowExW`, `DefWindowProcW`,
`GetMessageW`, `TranslateMessage`, `DispatchMessageW`), `kernel32.GetModuleHandleW`. Колбэк
`syscall.NewCallback(wndProc)` хранить в глобальной переменной. Окно не показывается (`WS_OVERLAPPED`
не нужен; достаточно message-only parent).

### 7.2 Детектор скачка монотонных часов

```go
func watchClockJump(ctx context.Context, resume chan<- struct{}) {
    t := time.NewTicker(5 * time.Second)
    defer t.Stop()
    last := time.Now()
    for {
        select {
        case <-ctx.Done():
            return
        case <-t.C:
            now := time.Now() // содержит монотонную компоненту
            if now.Sub(last) > 30*time.Second {
                select {
                case resume <- struct{}{}:
                default:
                }
            }
            last = now
        }
    }
}
```

### 7.3 Действия при resume (единый обработчик, с дедупом)

Событие resume может прийти дважды (и от окна, и от детектора) — дебаунс 3–5 c. Обработчик:

1. `CloseIdleConnections()` на **всех** per-key `http.Transport` (реестр транспортов в `internal/netstack`).
2. Проверить живость sing-box (процесс + порт + IP-чекер); при необходимости — check-gated рестарт.
3. Снять **ложные** cooldown только для сетевых состояний: `COOLDOWN_TRANSIENT` и `COOLDOWN_PROXY`
   перевести в `ACTIVE` (добавить метод репозитория, например
   `ClearTransientCooldowns(ctx, states...)`). `COOLDOWN_RATE_LIMIT`, `COOLDOWN_QUOTA`,
   `COOLDOWN_FREE_TIER_BLOCK` и `INVALID` **не сбрасывать** — их таймеры и причины сохраняются.
4. Перезапустить фоновую IP-проверку и проверку обновлений.
5. Записать событие в `events.Hub` (`TypeState`/`TypeSingbox`) и лог.

## 8. Port Conflict Guard и `runtime.json`

- Порт по умолчанию `config.DefaultPort = 18080`, host строго `config.DefaultHost = "127.0.0.1"`.
- Проверка занятости — через реальный `net.Listen`; полученный listener **передаётся** в `http.Server.Serve`,
  чтобы не было гонки между проверкой и биндингом:

```go
func bindLoopback(preferred int, autoFallback bool) (net.Listener, int, error) {
    try := func(port int) (net.Listener, error) {
        return net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
    }
    ln, err := try(preferred)
    if err == nil {
        return ln, preferred, nil
    }
    if !autoFallback {
        return nil, 0, fmt.Errorf("порт %d занят: %w (включите auto_port_fallback или освободите порт)", preferred, err)
    }
    ln, err = try(0) // свободный порт выберет ОС
    if err != nil {
        return nil, 0, err
    }
    return ln, ln.Addr().(*net.TCPAddr).Port, nil
}
```

- Настройка `auto_port_fallback` (`SettingAutoPortFallback`). Если fallback выключен и порт занят —
  показать Toast с номером порта и ошибкой, записать в лог, завершиться с ненулевым кодом (не «молча»).
- Фактический порт/host/pid/время/версия атомарно записываются в `config.Paths.RuntimePath`
  (`data/runtime.json`, константа `config.RuntimeFileName`):

```json
{
  "host": "127.0.0.1",
  "port": 18081,
  "pid": 12348,
  "started_at": "2026-12-31T12:00:00Z",
  "version": "v1.0.0"
}
```

- После смены порта автоматически пересинхронизировать `baseURL` в `opencode.json(c)` через патчер
  (`opencode-protocol-guard`), чтобы провайдер не указывал на мёртвый порт.
- Всегда биндинг только loopback; никаких `0.0.0.0`.

## 9. Сборка PE-ресурсов и два бинарника

### 9.1 go-winres

- Ресурсы (иконка, Version Info, манифест) — через `github.com/tc-hib/go-winres` (pure Go, без
  внешнего компилятора). Каноническое расположение — `cmd/ocpool/winres/winres.json` рядом с
  `main.go` (либо `winres/winres.json` в корне с генерацией `.syso` в пакет `cmd/ocpool`; важно, чтобы
  `rsrc_windows_amd64.syso` лежал в каталоге main-пакета, иначе ресурсы не влинкуются).
- `.syso` игнорируется `.gitignore` (`*.syso`) и генерируется перед каждой сборкой командой
  `go-winres make`.

Минимальный `winres.json`:

```json
{
  "RT_GROUP_ICON": {
    "APP": {
      "0000": ["icon.png"]
    }
  },
  "RT_VERSION": {
    "#1": {
      "0000": {
        "fixed": {
          "file_version": "1.0.0.0",
          "product_version": "1.0.0.0"
        },
        "info": {
          "0409": {
            "ProductName": "OCPool",
            "FileDescription": "OpenCode Free Pool — локальный ротатор ключей и прокси",
            "CompanyName": "OCPool",
            "LegalCopyright": "OCPool",
            "OriginalFilename": "ocpool.exe"
          }
        }
      }
    }
  },
  "RT_MANIFEST": {
    "#1": {
      "0409": {
        "identity": {
          "name": "OCPool.Desktop",
          "version": "1.0.0.0"
        },
        "ui-access": false,
        "dpi-awareness": "per-monitor-v2",
        "requested-execution-level": "asInvoker"
      }
    }
  }
}
```

### 9.2 Флаги сборки

GUI-бинарник (без консоли):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; go-winres make; $env:CGO_ENABLED="0"; go build -trimpath -ldflags "-s -w -H=windowsgui -X ocpool/internal/version.Version=v1.0.0 -X ocpool/internal/version.Commit=local -X ocpool/internal/version.BuildDate=2026-12-31T00:00:00Z -X ocpool/internal/updater.DefaultRepo=owner/repo" -o dist\ocpool-windows-amd64.exe .\cmd\ocpool
```

Console-бинарник для отладки (без `-H=windowsgui`; видны `slog` и panic):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="0"; go build -trimpath -ldflags "-s -w -X ocpool/internal/version.Version=v1.0.0-dev -X ocpool/internal/version.Commit=local -X ocpool/internal/version.BuildDate=2026-12-31T00:00:00Z" -o dist\ocpool-windows-amd64-console.exe .\cmd\ocpool
```

Те же флаги и имена ассетов — в GitHub Actions (навык `github-release-devops`). Отладочный запуск
GUI-сборки из терминала не покажет stdout — для логов использовать файл `data/logs/ocpool.log`
(lumberjack) либо console-бинарник.

## 10. Атомарное самообновление

Последовательность обязательна (иначе блокировка exe/SQLite и битый релиз):

1. Проверить GitHub Releases (`/repos/{owner}/{repo}/releases/latest`; для приватного —
   `Authorization: Bearer <PAT>`; скачивание ассетов через `/releases/assets/{id}` с
   `Accept: application/octet-stream`). Сравнить SemVer.
2. Скачать `ocpool-windows-amd64.exe` во временный файл, проверить SHA256 по `checksums.txt`
   (формат `<hash>  <filename>`) или digest; при несовпадении **отменить обновление**, удалить файл,
   уведомить.
3. Перевести сервер в drain: перестать принимать новые запросы (`http.Server.Shutdown(ctx)` с
   таймаутом), дождаться завершения in-flight (или таймаута), остановить hedge.
4. Остановить watchdog и sing-box: закрыть Job Object handle — `KILL_ON_JOB_CLOSE` убьёт ядро;
   убедиться, что процесс sing-box исчез (опрос/таймаут).
5. `Store.Checkpoint(ctx)` → `PRAGMA wal_checkpoint(TRUNCATE)` (уже реализовано), затем `Store.Close()`
   (дожимает batch-writer и закрывает пулы), чтобы не было блокировки файлов БД.
6. Переименовать **запущенный** `ocpool.exe` в `ocpool.exe.old`: Windows разрешает переименование
   выполняемого образа в том же томе (но не удаление).
7. Перенести/скопировать новый файл на исходный путь (`ocpool.exe`), проверить размер и хеш.
8. Запустить новый `ocpool.exe --cleanup-old` (detached, `CREATE_NO_WINDOW`, не в старый джоб).
9. Старый процесс завершается. Новый при старте с `--cleanup-old` удаляет `ocpool.exe.old` и прочие
   `*.old`; если удаление сразу не удалось (дескриптор ещё не закрыт), повторить с экспоненциальной
   задержкой в течение ~30 c, затем оставить до следующего старта.
10. Если шаг 7 не удался — откат: удалить частичный новый файл, переименовать `ocpool.exe.old`
    обратно в `ocpool.exe`, записать ошибку и уведомить; текущий старый процесс продолжает работу.

Ограничение: если exe лежит в защищённом каталоге (`Program Files`), переименование может потребовать
elevated-прав. OCPool по ТЗ portable (exe рядом с `data/` либо данные в `%LOCALAPPDATA%\OCPool`);
при ошибке доступа обновление отменяется с понятным сообщением и ссылкой на ручную замену.

## 11. Чек-лист

- [ ] Весь Win32-код в `*_windows.go`, для остальных ОС есть `*_other.go`; `GOOS=linux go build ./...` зелёный.
- [ ] Мьютекс `Local\OCPool_SingleInstance_v1` и `ERROR_ALREADY_EXISTS` обрабатываются; второй запуск открывает UI.
- [ ] sing-box и прочие дети в Job Object с `KILL_ON_JOB_CLOSE`; после `taskkill /F ocpool.exe` дети исчезают.
- [ ] Автозапуск пишет `"путь\ocpool.exe" --minimized` в HKCU Run с кавычками.
- [ ] Toast идёт через encoded PowerShell + env-переменные; антиспам и разрешение настроек работают.
- [ ] Resume ловится и через `WM_POWERBROADCAST`, и через скачок часов >30 c; чистятся только transient/proxy cooldown.
- [ ] Порт проверяется через удержанный listener; фактический порт в `runtime.json`; baseURL OpenCode пересинхронен.
- [ ] Ресурсы генерируются `go-winres make`; собраны GUI (`-H=windowsgui`) и console варианты.
- [ ] Самообновление: проверка хеша → drain → остановка джоба → checkpoint → rename .old → новый exe → `--cleanup-old`.

## 12. Команды проверки

Базовые проверки модуля (с обязательным префиксом dev-окружения):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; go build ./...; go vet ./...
```

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="1"; go test -race -count=1 ./...
```

Кроссплатформенная компиляция платформенных пакетов (проверка build-тегов и `*_other.go`):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="0"; $env:GOOS="linux"; go build ./...; $code=$LASTEXITCODE; Remove-Item Env:GOOS; exit $code
```

Проверка синтаксиса вшитого Toast-скрипта (без показа уведомления):

```powershell
. D:\ocpool-dev.ps1; $p="D:\OpenCode Free Pool\ocpool\.opencode\skills\windows-zero-touch\references\toast.ps1"; $e=$null; [System.Management.Automation.Language.Parser]::ParseFile($p,[ref]$null,[ref]$e) | Out-Null; if ($e.Count) { $e | ForEach-Object { $_.Message }; exit 1 } else { "TOAST_PS1_OK" }
```

Генерация PE-ресурсов и обеих сборок (после появления `cmd/ocpool`):

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool\cmd\ocpool"; go-winres make; Set-Location "D:\OpenCode Free Pool\ocpool"; $env:CGO_ENABLED="0"; go build -trimpath -ldflags "-s -w -H=windowsgui -X ocpool/internal/version.Version=v1.0.0-dev" -o dist\ocpool-windows-amd64.exe .\cmd\ocpool; go build -trimpath -ldflags "-s -w -X ocpool/internal/version.Version=v1.0.0-dev" -o dist\ocpool-windows-amd64-console.exe .\cmd\ocpool
```

Проверка автозапуска в реестре (после включения тумблера; ожидается строка с `--minimized`):

```powershell
. D:\ocpool-dev.ps1; Get-ItemProperty -Path "HKCU:\Software\Microsoft\Windows\CurrentVersion\Run" -Name OCPool -ErrorAction SilentlyContinue | Select-Object -ExpandProperty OCPool
```

Проверка фактического порта и runtime-снапшота:

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; Get-Content "$env:LOCALAPPDATA\OCPool\runtime.json" -ErrorAction SilentlyContinue; Get-NetTCPConnection -State Listen -LocalAddress 127.0.0.1 -ErrorAction SilentlyContinue | Where-Object { $_.LocalPort -ge 18080 -and $_.LocalPort -le 18099 } | Select-Object LocalPort,OwningProcess
```

Ручной тест Job Object (после запуска OCPool и sing-box): убить OCPool и убедиться, что sing-box исчез:

```powershell
. D:\ocpool-dev.ps1; Get-Process sing-box -ErrorAction SilentlyContinue | Select-Object Id,ProcessName; Stop-Process -Name ocpool -Force -ErrorAction SilentlyContinue; Start-Sleep -Seconds 2; $left = Get-Process sing-box -ErrorAction SilentlyContinue; if ($left) { "JOB_FAILED: sing-box alive: $($left.Id -join ',')" } else { "JOB_OK: sing-box terminated with ocpool" }
```

Проверка очистки `*.old` и checkpoint после обновления — в каталоге exe и в данных:

```powershell
. D:\ocpool-dev.ps1; Set-Location "D:\OpenCode Free Pool\ocpool"; Get-ChildItem -Recurse -Filter *.old -ErrorAction SilentlyContinue | Select-Object FullName; Get-ChildItem "$env:LOCALAPPDATA\OCPool\*.db-wal" -ErrorAction SilentlyContinue | Select-Object Name,Length
```
