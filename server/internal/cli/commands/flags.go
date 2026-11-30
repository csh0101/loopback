package commands

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/csh0101/loopback/server/internal/cli"
)

// flagKind 是命令参数的类型（SPEC §7.2）。
type flagKind int

const (
	flagString flagKind = iota // --name VALUE，最多一次
	flagList                   // --name VALUE，可重复
	flagBool                   // --name（或 --name=true/false）
)

// flagSpec 声明一个命令参数。
type flagSpec struct {
	name string // 含前缀 --
	kind flagKind
}

// parsedArgs 是解析结果：位置参数与各参数的取值。
type parsedArgs struct {
	positional []string
	values     map[string][]string
	bools      map[string]bool
}

// has 报告参数是否出现过。
func (p *parsedArgs) has(name string) bool {
	_, ok := p.values[name]
	return ok || p.bools[name]
}

// str 返回字符串参数的值；没出现时为 ""。
func (p *parsedArgs) str(name string) string {
	if v := p.values[name]; len(v) > 0 {
		return v[len(v)-1]
	}
	return ""
}

// list 返回可重复参数的全部取值。
func (p *parsedArgs) list(name string) []string { return p.values[name] }

// flag 返回布尔参数的值。
func (p *parsedArgs) flag(name string) bool { return p.bools[name] }

// parseArgs 解析命令自己的参数（全局参数已由 cli 取走，§7.1）。
// 支持 `--name VALUE` 与 `--name=VALUE`；以 - 开头的值使用等号传入；`--` 之后全部是位置参数。
// 未知参数、缺值、重复的单值参数都是用法错误（§7.3 退出码 1）。
func parseArgs(args []string, specs []flagSpec, maxPositional int) (*parsedArgs, error) {
	byName := make(map[string]flagSpec, len(specs))
	for _, s := range specs {
		byName[s.name] = s
	}
	p := &parsedArgs{values: map[string][]string{}, bools: map[string]bool{}}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			p.positional = append(p.positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "--") || arg == "-" {
			if strings.HasPrefix(arg, "-") && arg != "-" && !isNumber(arg) {
				return nil, cli.UsageErrorf("未知参数：%s", arg)
			}
			p.positional = append(p.positional, arg)
			continue
		}
		name, inline, hasInline := strings.Cut(arg, "=")
		spec, ok := byName[name]
		if !ok {
			return nil, cli.UsageErrorf("未知参数：%s", name)
		}
		switch spec.kind {
		case flagBool:
			v := true
			if hasInline {
				b, err := strconv.ParseBool(inline)
				if err != nil {
					return nil, cli.UsageErrorf("%s 只接受 true 或 false", name)
				}
				v = b
			}
			p.bools[name] = v
		default:
			var v string
			if hasInline {
				v = inline
			} else {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return nil, cli.UsageErrorf("%s 需要一个值", name)
				}
				i++
				v = args[i]
			}
			if spec.kind == flagString {
				if _, dup := p.values[name]; dup {
					return nil, cli.UsageErrorf("%s 只能出现一次", name)
				}
			}
			p.values[name] = append(p.values[name], v)
		}
	}
	if len(p.positional) > maxPositional {
		return nil, cli.UsageErrorf("多余的参数：%s", strings.Join(p.positional[maxPositional:], " "))
	}
	return p, nil
}

// validateText checks the service's normalized length without altering the RPC payload.
// Questions and submissions retain their original whitespace and use raw length.
func (p *parsedArgs) validateText(name string, min, max int, raw bool) error {
	for _, value := range p.list(name) {
		visible := strings.Map(func(r rune) rune {
			if unicode.IsControl(r) && !unicode.IsSpace(r) {
				return -1
			}
			return r
		}, value)
		normalized := strings.Join(strings.Fields(visible), " ")
		length := utf8.RuneCountInString(normalized)
		if raw {
			length = utf8.RuneCountInString(value)
		}
		if length < min || length > max || (min > 0 && normalized == "") {
			return cli.UsageErrorf("%s 需要 %d–%d 个字符", name, min, max)
		}
	}
	return nil
}

// isNumber 让 `-1` 这样的负数作为位置参数（交给后续校验报错），而不是当成未知参数。
func isNumber(s string) bool {
	_, err := strconv.ParseFloat(s, 64)
	return err == nil
}

// parseSeconds 解析秒数参数：整数，范围 [lo, hi]（§6.5.1 wait_s 0..300、timeout_s 1..300）。
func parseSeconds(name, s string, lo, hi int) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < lo || n > hi {
		return 0, cli.UsageErrorf("%s 需要 %d–%d 之间的整数秒：%q", name, lo, hi, s)
	}
	return n, nil
}

// parseNonNegInt 解析非负整数（--step、--after）。
func parseNonNegInt(name, s string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0, cli.UsageErrorf("%s 需要非负整数：%q", name, s)
	}
	return n, nil
}

// requireOne 要求恰好一个位置参数（事项编号等），返回它。
func requireOne(p *parsedArgs, what string) (string, error) {
	if len(p.positional) != 1 {
		return "", cli.UsageError(fmt.Sprintf("缺少%s", what))
	}
	return p.positional[0], nil
}
