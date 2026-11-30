package commands

import (
	"context"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/csh0101/loopback/server/internal/cli"
	"github.com/csh0101/loopback/server/internal/protocol"
)

func init() {
	reg("items push", "命令行来源投递事项：--source NAME --ref K --title S [--summary S] [--kind task|self|wait] [--url U] [--channel-label S] [--sender S] [--assign AGENT] [--wait-on S]", runItemsPush)
	reg("sources report", "命令行来源上报状态：--source NAME --status ok|auth_failed|error [--message S]", runSourcesReport)
}

// requireSource 要求以来源身份调用（SPEC §7.2 `--source NAME`、§9.3）。
func requireSource(c *cli.Context) error {
	if c.Identity.Kind != protocol.ClientSource || c.Identity.Name == "" {
		return cli.UsageError("需要 --source NAME（或 LOOPBACK_SOURCE）")
	}
	return nil
}

// runItemsPush 实现 `items push`（SPEC §7.2、§6.5.3 items.push、§9.3）。
func runItemsPush(ctx context.Context, c *cli.Context, args []string) error {
	p, err := parseArgs(args, []flagSpec{
		{"--ref", flagString}, {"--title", flagString}, {"--summary", flagString}, {"--kind", flagString},
		{"--url", flagString}, {"--channel-label", flagString}, {"--sender", flagString},
		{"--assign", flagString}, {"--wait-on", flagString},
	}, 0)
	if err != nil {
		return err
	}
	if err := requireSource(c); err != nil {
		return err
	}
	if utf8.RuneCountInString(p.str("--ref")) > 128 {
		return cli.UsageError("--ref 最多 128 个字符")
	}
	if p.str("--ref") == "" {
		return cli.UsageError("需要 --ref")
	}
	if p.str("--title") == "" {
		return cli.UsageError("需要 --title")
	}
	params := protocol.ItemsPushParams{
		Ref: p.str("--ref"), Title: p.str("--title"), Summary: optStr(p, "--summary"),
		ChannelLabel: optStr(p, "--channel-label"), SenderLabel: optStr(p, "--sender"), URL: optStr(p, "--url"),
		Assign: optStr(p, "--assign"), WaitOnLabel: optStr(p, "--wait-on"),
	}
	if p.has("--kind") {
		switch k := protocol.PushKind(p.str("--kind")); k {
		case protocol.PushKindTask, protocol.PushKindSelf, protocol.PushKindWait:
			params.Kind = k
		default:
			return cli.UsageErrorf("--kind 只接受 task、self、wait：%q", k)
		}
	}
	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	var res protocol.ItemsPushResult
	if err := s.mutate(ctx, protocol.MethodItemsPush, params, &res); err != nil {
		return err
	}
	return c.Emit(res, func(w io.Writer) {
		fmt.Fprintf(w, "item_id=%s deduplicated=%t\n", res.ItemID, res.Deduplicated)
	})
}

// runSourcesReport 实现 `sources report`（SPEC §7.2、§6.5.3 sources.report：message ≤200 字符）。
func runSourcesReport(ctx context.Context, c *cli.Context, args []string) error {
	p, err := parseArgs(args, []flagSpec{{"--status", flagString}, {"--message", flagString}}, 0)
	if err != nil {
		return err
	}
	if err := requireSource(c); err != nil {
		return err
	}
	if utf8.RuneCountInString(p.str("--message")) > 200 {
		return cli.UsageError("--message 最多 200 个字符")
	}
	st := protocol.ReportStatus(p.str("--status"))
	switch st {
	case protocol.ReportStatusOK, protocol.ReportStatusAuthFailed, protocol.ReportStatusError:
	default:
		return cli.UsageErrorf("--status 只接受 ok、auth_failed、error：%q", st)
	}
	s, err := open(ctx, c)
	if err != nil {
		return err
	}
	defer s.close()
	var res protocol.MutationResult
	if err := s.mutate(ctx, protocol.MethodSourcesReport, protocol.SourcesReportParams{Status: st, Message: optStr(p, "--message")}, &res); err != nil {
		return err
	}
	return c.Emit(res, func(w io.Writer) { fmt.Fprintf(w, "status=%s\n", st) })
}
