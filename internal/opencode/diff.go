package opencode

import (
	"fmt"
	"strings"
)

// lineOp — операция LCS.
type lineOp struct {
	kind byte // ' ' equal, '-' delete, '+' insert
	text string
}

// lineDiff строит построчный diff (LCS) без внешних зависимостей.
func lineDiff(a, b string) []lineOp {
	la := splitLines(a)
	lb := splitLines(b)
	n, m := len(la), len(lb)

	// Таблица длин общих подпоследовательностей.
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if la[i] == lb[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}

	var ops []lineOp
	i, j := 0, 0
	for i < n && j < m {
		if la[i] == lb[j] {
			ops = append(ops, lineOp{' ', la[i]})
			i++
			j++
		} else if lcs[i+1][j] >= lcs[i][j+1] {
			ops = append(ops, lineOp{'-', la[i]})
			i++
		} else {
			ops = append(ops, lineOp{'+', lb[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, lineOp{'-', la[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, lineOp{'+', lb[j]})
	}
	return ops
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	// Финальный перевод строки не даёт пустую значимую строку.
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// UnifiedDiff возвращает компактный unified-diff с заголовками и контекстом.
func UnifiedDiff(original, patched, path string) string {
	ops := lineDiff(original, patched)
	var b strings.Builder
	b.WriteString("--- ")
	b.WriteString(path)
	b.WriteString("\n+++ ")
	b.WriteString(path)
	b.WriteString("\n")

	// Позиции изменений в последовательности ops.
	var changes []int
	for idx, op := range ops {
		if op.kind != ' ' {
			changes = append(changes, idx)
		}
	}
	if len(changes) == 0 {
		return b.String() + "(нет изменений)\n"
	}

	const ctxLines = 3
	// Границы хуков в индексах ops: [start, end].
	type hunk struct{ start, end int }
	var hunks []hunk
	start := maxInt(0, changes[0]-ctxLines)
	end := minInt(len(ops)-1, changes[0]+ctxLines)
	for _, c := range changes[1:] {
		cs := maxInt(0, c-ctxLines)
		ce := minInt(len(ops)-1, c+ctxLines)
		if cs <= end+1 {
			if ce > end {
				end = ce
			}
		} else {
			hunks = append(hunks, hunk{start, end})
			start, end = cs, ce
		}
	}
	hunks = append(hunks, hunk{start, end})

	for _, h := range hunks {
		oldStart, newStart := lineNumbersAt(ops, h.start)
		oldCount, newCount := 0, 0
		for k := h.start; k <= h.end; k++ {
			switch ops[k].kind {
			case ' ', '-':
				oldCount++
			}
			switch ops[k].kind {
			case ' ', '+':
				newCount++
			}
		}
		b.WriteString(fmt.Sprintf("@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount))
		for k := h.start; k <= h.end; k++ {
			b.WriteByte(ops[k].kind)
			b.WriteString(ops[k].text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// lineNumbersAt возвращает номера строк (old, new), соответствующие позиции ops-индекса.
func lineNumbersAt(ops []lineOp, idx int) (int, int) {
	oldLine, newLine := 1, 1
	for k := 0; k < idx && k < len(ops); k++ {
		switch ops[k].kind {
		case ' ':
			oldLine++
			newLine++
		case '-':
			oldLine++
		case '+':
			newLine++
		}
	}
	return oldLine, newLine
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
