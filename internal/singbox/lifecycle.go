package singbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// execCommandContext — реальная фабрика exec.Cmd (подменяется в тестах через поле Manager).
func execCommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, name, args...)
}

// Start запускает sing-box с текущим config.json и поднимает watchdog.
// Если процесс уже запущен, Start возвращает nil (идемпотентно).
func (m *Manager) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("singbox: Start отменён: %w", err)
	}
	if err := m.ensureDirs(); err != nil {
		return err
	}

	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("singbox: менеджер закрыт через Close")
	}
	if m.run != nil {
		m.mu.Unlock()
		return nil // уже работает (или запускается)
	}
	configPath := m.configFilePath()
	if _, err := os.Stat(configPath); err != nil {
		m.mu.Unlock()
		return fmt.Errorf("singbox: конфиг не найден (%s): сначала вызовите ApplyNodes: %w", configPath, err)
	}
	bin := m.resolveBinaryPathLocked()
	if _, err := os.Stat(bin); err != nil {
		m.mu.Unlock()
		return fmt.Errorf("singbox: бинарник sing-box не найден (%s): вызовите EnsureCore или задайте BinaryPath: %w", bin, err)
	}
	job, err := newKillOnCloseJob()
	if err != nil {
		m.mu.Unlock()
		return fmt.Errorf("singbox: создать Job Object: %w", err)
	}
	genCtx, cancel := context.WithCancel(context.Background())
	run := &runHandle{
		ctx:    genCtx,
		cancel: cancel,
		job:    job,
		doneCh: make(chan struct{}),
	}
	m.run = run
	m.status.ConfigPath = configPath
	m.status.BinaryPath = bin
	m.mu.Unlock()

	// Первый запуск выполняем синхронно, чтобы вернуть вызывающему ошибку старта.
	cmd, log, err := m.launchProcess(genCtx, bin, configPath, job)
	if err != nil {
		cancel()
		run.closeJob()
		m.mu.Lock()
		if m.run == run {
			m.run = nil
		}
		m.mu.Unlock()
		return err
	}

	m.markCmd(cmd, log)

	m.wg.Add(1)
	go m.watchdog(run, bin, configPath, cmd, log)

	m.emit()
	m.publish(map[string]any{
		"event":  "started",
		"pid":    cmd.Process.Pid,
		"binary": bin,
	})
	return nil
}

// launchProcess создаёт и запускает процесс sing-box, назначает ему Job Object.
func (m *Manager) launchProcess(ctx context.Context, bin, configPath string, job jobHandle) (*exec.Cmd, *tailBuffer, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, fmt.Errorf("singbox: запуск отменён: %w", err)
	}
	cmd := m.execContext(ctx, bin, "run", "-c", configPath)
	applySysProcAttr(cmd)

	log := &tailBuffer{max: maxLogTail}
	cmd.Stdout = log
	cmd.Stderr = log

	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("singbox: не удалось запустить %s run -c %s: %w", bin, configPath, err)
	}
	if err := assignProcessToJob(job, cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, nil, err
	}
	return cmd, log, nil
}

func (m *Manager) markCmd(cmd *exec.Cmd, log *tailBuffer) {
	m.mu.Lock()
	m.cmd = cmd
	m.cmdLog = log
	m.status.Running = true
	if cmd.Process != nil {
		m.status.PID = cmd.Process.Pid
	}
	m.status.LastError = ""
	m.mu.Unlock()
}

// watchdog следит за процессом и перезапускает его с экспоненциальным backoff.
// Все выходы из цикла освобождают run (close(doneCh), close job) через defer.
func (m *Manager) watchdog(run *runHandle, bin, configPath string, firstCmd *exec.Cmd, firstLog *tailBuffer) {
	defer m.wg.Done()
	defer close(run.doneCh)
	defer run.closeJob()

	cmd := firstCmd
	log := firstLog
	attempts := 0

	for {
		// После падения cmd==nil: ждём backoff и перезапускаем.
		if cmd == nil {
			delay := backoffDelay(attempts)
			m.publish(map[string]any{
				"event":        "restart_scheduled",
				"attempt":      attempts,
				"backoff_ms":   delay.Milliseconds(),
				"max_attempts": maxConsecutiveRestarts,
			})
			if !sleepWithContext(run.ctx, delay) {
				m.finishGeneration(run)
				return
			}
			newCmd, newLog, lerr := m.launchProcess(run.ctx, bin, configPath, run.job)
			if lerr != nil {
				attempts++
				m.setLastError("перезапуск не удался (попытка %d): %s", attempts, lerr.Error())
				if attempts > maxConsecutiveRestarts {
					m.setLastError("sing-box не запускается; watchdog остановлен после %d попыток: %s", attempts, lerr.Error())
					m.finishGeneration(run)
					m.emit()
					return
				}
				continue // cmd остаётся nil — снова backoff и попытка
			}
			cmd = newCmd
			log = newLog
			m.markCmd(cmd, log)
			m.publish(map[string]any{"event": "restarted", "pid": cmd.Process.Pid})
		}

		startedAt := time.Now()
		stopped, waitErr := m.watchOnce(run, cmd, &attempts, startedAt)
		if stopped {
			m.finishGeneration(run)
			return
		}

		// Процесс неожиданно завершился.
		attempts++
		tail := ""
		if log != nil {
			tail = log.String()
		}
		lastErr := formatProcessError(waitErr, tail)

		m.mu.Lock()
		m.status.Restarts++
		restarts := m.status.Restarts
		m.status.Running = false
		m.status.PID = 0
		m.cmd = nil
		m.cmdLog = nil
		m.status.LastError = truncateString(lastErr, 4000)
		m.mu.Unlock()

		m.publish(map[string]any{
			"event":    "crashed",
			"restarts": restarts,
			"attempt":  attempts,
			"error":    truncateString(lastErr, 1000),
		})

		if attempts > maxConsecutiveRestarts {
			m.setLastError("sing-box завершается слишком часто; watchdog остановлен после %d последовательных сбоев: %s",
				maxConsecutiveRestarts, truncateString(lastErr, 1500))
			m.finishGeneration(run)
			m.emit()
			return
		}

		// Помечаем необходимость перезапуска: в начале следующей итерации
		// сработает backoff.
		cmd = nil
		log = nil
	}
}

// watchOnce блокируется до завершения процесса, остановки generation или
// тика живости (раз в 5 c). После stableUptime успешной работы сбрасывает
// счётчик последовательных попыток.
func (m *Manager) watchOnce(run *runHandle, cmd *exec.Cmd, attempts *int, startedAt time.Time) (stopped bool, runErr error) {
	exited := make(chan error, 1)
	go func() {
		exited <- cmd.Wait()
	}()

	ticker := time.NewTicker(livenessInterval)
	defer ticker.Stop()
	resetDone := false

	for {
		select {
		case <-run.ctx.Done():
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			select {
			case <-exited:
			case <-time.After(3 * time.Second):
			}
			return true, nil
		case err := <-exited:
			return false, err
		case <-ticker.C:
			// Раз в 5 секунд проверяем живость: раз мы ещё не получили из exited,
			// процесс жив (cmd.Wait не завершился). Дополнительно сбрасываем
			// backoff после 60 секунд стабильной работы.
			if !resetDone && time.Since(startedAt) >= stableUptime {
				resetDone = true
				*attempts = 0
			}
		}
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func backoffDelay(attempts int) time.Duration {
	switch {
	case attempts <= 1:
		return 5 * time.Second
	case attempts == 2:
		return 10 * time.Second
	case attempts == 3:
		return 30 * time.Second
	default:
		return 60 * time.Second
	}
}

func formatProcessError(waitErr error, tail string) string {
	head := "процесс sing-box завершился"
	if waitErr != nil {
		head = waitErr.Error()
	}
	tail = strings.TrimSpace(stripANSI(tail))
	if tail == "" {
		return head
	}
	// Берём последние непустые строки вывода — обычно там FATAL с причиной.
	lines := strings.Split(tail, "\n")
	var kept []string
	for i := len(lines) - 1; i >= 0 && len(kept) < 12; i-- {
		l := strings.TrimSpace(lines[i])
		if l == "" {
			continue
		}
		kept = append([]string{l}, kept...)
	}
	detail := strings.Join(kept, "\n")
	detail = truncateString(detail, 1800)
	return head + " | вывод: " + detail
}

// finishGeneration снимает поколение run со статуса менеджера (если оно ещё активно).
func (m *Manager) finishGeneration(run *runHandle) {
	m.mu.Lock()
	if m.run == run {
		m.run = nil
		m.cmd = nil
		m.cmdLog = nil
	}
	m.status.Running = false
	m.status.PID = 0
	m.mu.Unlock()
	m.emit()
}

// Stop останавливает watchdog и текущий процесс. На Windows закрытие Job
// Object (KILL_ON_JOB_CLOSE) добивает дочерний sing-box. Идемпотентен.
func (m *Manager) Stop() error {
	m.mu.Lock()
	run := m.run
	cmd := m.cmd
	m.run = nil
	m.cmd = nil
	m.status.Running = false
	m.status.PID = 0
	m.mu.Unlock()

	if run == nil {
		m.emit()
		return nil
	}

	run.cancel()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}

	select {
	case <-run.doneCh:
	case <-time.After(stopWaitTimeout):
		// Watchdog не успел завершиться — форсим закрытие job (KILL_ON_JOB_CLOSE).
		run.closeJob()
		select {
		case <-run.doneCh:
		case <-time.After(2 * time.Second):
		}
	}
	run.closeJob()

	m.emit()
	m.publish(map[string]any{"event": "stopped"})
	return nil
}
