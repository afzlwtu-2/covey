// Unified diffs for agents that report a file edit as its old and new text (ACP), so every agent's edits render the same way.
package agentchat

import (
	"fmt"
	"strings"
)

// unifiedDiff renders an ACP diff (old/new file text) as a unified diff with 3 lines of context.
// Large middles fall back to a whole-block replacement instead of an O(n·m) table.
func unifiedDiff(path string, oldText *string, newText string) string {
	var b strings.Builder
	if oldText == nil {
		b.WriteString("--- /dev/null\n")
	} else {
		b.WriteString("--- a/" + strings.TrimPrefix(path, "/") + "\n")
	}
	b.WriteString("+++ b/" + strings.TrimPrefix(path, "/") + "\n")
	var a []string
	if oldText != nil {
		a = splitLines(*oldText)
	}
	c := splitLines(newText)
	ops := diffLines(a, c)
	writeHunks(&b, ops, 3)
	return b.String()
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

type diffOp struct {
	kind byte // ' ', '-', '+'
	text string
	ai   int // line index in old (for ' ' and '-')
	bi   int // line index in new (for ' ' and '+')
}

const maxDiffCells = 4_000_000

func diffLines(a, b []string) []diffOp {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var ops []diffOp
	for i := 0; i < pre; i++ {
		ops = append(ops, diffOp{' ', a[i], i, i})
	}
	am, bm := a[pre:len(a)-suf], b[pre:len(b)-suf]
	n, m := len(am), len(bm)
	if n > 0 && m > 0 && n*m <= maxDiffCells {
		// LCS table over the changed middle.
		w := m + 1
		t := make([]int32, (n+1)*w)
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if am[i] == bm[j] {
					t[i*w+j] = t[(i+1)*w+j+1] + 1
				} else if t[(i+1)*w+j] >= t[i*w+j+1] {
					t[i*w+j] = t[(i+1)*w+j]
				} else {
					t[i*w+j] = t[i*w+j+1]
				}
			}
		}
		i, j := 0, 0
		for i < n && j < m {
			switch {
			case am[i] == bm[j]:
				ops = append(ops, diffOp{' ', am[i], pre + i, pre + j})
				i++
				j++
			case t[(i+1)*w+j] >= t[i*w+j+1]:
				ops = append(ops, diffOp{'-', am[i], pre + i, pre + j})
				i++
			default:
				ops = append(ops, diffOp{'+', bm[j], pre + i, pre + j})
				j++
			}
		}
		for ; i < n; i++ {
			ops = append(ops, diffOp{'-', am[i], pre + i, pre + j})
		}
		for ; j < m; j++ {
			ops = append(ops, diffOp{'+', bm[j], pre + i, pre + j})
		}
	} else {
		for i := range am {
			ops = append(ops, diffOp{'-', am[i], pre + i, pre})
		}
		for j := range bm {
			ops = append(ops, diffOp{'+', bm[j], pre + n, pre + j})
		}
	}
	for k := 0; k < suf; k++ {
		ops = append(ops, diffOp{' ', a[len(a)-suf+k], len(a) - suf + k, len(b) - suf + k})
	}
	return ops
}

func writeHunks(b *strings.Builder, ops []diffOp, ctx int) {
	i := 0
	for i < len(ops) {
		for i < len(ops) && ops[i].kind == ' ' {
			i++
		}
		if i >= len(ops) {
			return
		}
		start := max(i-ctx, 0)
		end := i
		// Extend while the next change is within 2·ctx unchanged lines.
		for {
			for end < len(ops) && ops[end].kind != ' ' {
				end++
			}
			k := end
			for k < len(ops) && ops[k].kind == ' ' && k-end < 2*ctx {
				k++
			}
			if k < len(ops) && ops[k].kind != ' ' {
				end = k
				continue
			}
			end = min(end+ctx, len(ops))
			break
		}
		h := ops[start:end]
		oldStart, newStart, oldN, newN := -1, -1, 0, 0
		for _, op := range h {
			if op.kind != '+' {
				if oldStart < 0 {
					oldStart = op.ai
				}
				oldN++
			}
			if op.kind != '-' {
				if newStart < 0 {
					newStart = op.bi
				}
				newN++
			}
		}
		if oldStart < 0 {
			oldStart = h[0].ai
		}
		if newStart < 0 {
			newStart = h[0].bi
		}
		os, ns := oldStart+1, newStart+1
		if oldN == 0 {
			os--
		}
		if newN == 0 {
			ns--
		}
		fmt.Fprintf(b, "@@ -%d,%d +%d,%d @@\n", os, oldN, ns, newN)
		for _, op := range h {
			b.WriteByte(op.kind)
			b.WriteString(op.text)
			b.WriteByte('\n')
		}
		i = end
	}
}
