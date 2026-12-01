package main

import (
	"bufio"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/jaredchao/jand/internal/transfer"
)

// history serves the commands that let a person see what happened in a
// chat: list, log and view. They read only this side's local state and
// transcript; nothing is fetched from the relay, and no token or key is shown.
func history(ctx context.Context, sub string, args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("jand chat "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	jsonOutput := fs.Bool("json", false, "JSON output")
	follow := fs.Bool("follow", false, "log: keep printing new entries")
	brief := fs.Bool("brief", false, "log: one line per entry, text clipped")
	outPath := fs.String("out", "", "view: write the page here")
	noOpen := fs.Bool("no-open", false, "view: do not open a browser")
	notify := fs.Bool("notify", false, "watch: also show a desktop notification")
	agent := fs.String("agent", "", "watch: notify an agent (codex)")
	thread := fs.String("thread", "", "watch: exact target agent session UUID")
	all := fs.Bool("all", false, "list: include chats that ended more than a week ago")
	if err := fs.Parse(args); err != nil {
		chatUsage(stderr)
		return 2
	}
	dir := transfer.DefaultStateDir()
	if sub != "watch" && (*agent != "" || *thread != "") {
		fmt.Fprintln(stderr, message("只有 chat watch 支持 --agent 和 --thread", "--agent and --thread are only supported by chat watch"))
		return 2
	}
	if sub == "watch" {
		if fs.NArg() != 1 {
			chatUsage(stderr)
			return 2
		}
		var agentNotify func(context.Context, string, transfer.WatchNotice) error
		if *agent != "" || *thread != "" {
			var err error
			agentNotify, err = codexWatchNotifier(*agent, *thread, *jsonOutput, out)
			if err != nil {
				if errors.Is(err, errCodexQueueReceiptsUnavailable) {
					if *jsonOutput {
						_ = json.NewEncoder(out).Encode(map[string]string{"event": "agent_notify_blocked", "state": "host_receipt_unavailable", "message": err.Error()})
					} else {
						fmt.Fprintln(stderr, err)
					}
					return 1
				}
				fmt.Fprintln(stderr, err)
				return 2
			}
		}
		if !*jsonOutput {
			fmt.Fprintln(out, message("正在观察 Agent 尚未读取的事件。按 Ctrl-C 停止观察，消息仍由 Agent 领取。", "Watching for events your agent has not read yet. Ctrl-C stops watching; it never takes messages from the agent."))
		}
		emit := watchPrinter(out, *jsonOutput)
		if *notify {
			print := emit
			emit = func(e transfer.Event) {
				print(e)
				if title, body := watchNotice(e); title != "" {
					desktopNotify(title, body)
				}
			}
		}
		var err error
		if agentNotify != nil {
			err = transfer.ChatWatchNotifyBatch(ctx, fs.Arg(0), 0, transfer.Options{Emit: emit}, agentNotify)
		} else {
			err = transfer.ChatWatch(ctx, fs.Arg(0), 0, transfer.Options{Emit: emit})
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			if ctx.Err() != nil {
				return 130
			}
			return 1
		}
		return 0
	}
	if sub == "list" {
		if fs.NArg() != 0 {
			chatUsage(stderr)
			return 2
		}
		list, err := transfer.ChatList(dir)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		hidden := 0
		if !*all {
			// Old finished chats only cost whoever reads the list, often an agent.
			cutoff := time.Now().Add(-7 * 24 * time.Hour)
			kept := list[:0]
			for _, c := range list {
				if (c.Status == "ended" || c.Status == "unknown") && c.Last.Before(cutoff) {
					hidden++
					continue
				}
				kept = append(kept, c)
			}
			list = kept
		}
		printList(out, list, *jsonOutput)
		if hidden > 0 && !*jsonOutput {
			fmt.Fprintf(out, message("（已隐藏 %d 个结束超过一周的对话，使用 --all 查看。）\n", "(%d chats that ended more than a week ago are hidden; --all shows them)\n"), hidden)
		}
		return 0
	}
	if fs.NArg() != 1 {
		chatUsage(stderr)
		return 2
	}
	summary, lines, err := transfer.ChatHistory(dir, fs.Arg(0))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	switch sub {
	case "log":
		if *jsonOutput {
			enc := json.NewEncoder(out)
			for _, l := range lines {
				enc.Encode(l)
			}
		} else if *brief {
			printBriefHeader(out, summary)
			for _, l := range lines {
				printBrief(out, summary.Role, l)
			}
		} else {
			printHeader(out, summary)
			for _, l := range lines {
				printLine(out, summary.Role, l)
			}
		}
		if *follow {
			return followLog(ctx, dir, summary, len(lines), *jsonOutput, out, stderr)
		}
		return 0
	default: // view
		path := *outPath
		if path == "" {
			path = filepath.Join(dir, summary.ID+".html")
		}
		recs, cerr := transfer.ChatCost(dir, summary.ID)
		if err := writeView(path, summary, lines, recs, cerr); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if *jsonOutput {
			json.NewEncoder(out).Encode(map[string]string{"event": "view", "chat": summary.ID, "path": path})
		} else {
			fmt.Fprintf(out, message("已写入 %s\n", "Wrote %s\n"), path)
		}
		if !*noOpen {
			if err := openBrowser(path); err != nil {
				fmt.Fprintf(stderr, message("浏览器打开失败（%v），请手动打开文件。\n", "Could not open a browser (%v); open the file yourself.\n"), err)
			}
		}
		return 0
	}
}

// watchPrinter shows what the peer sent that the agent has not read, and
// rings the terminal bell so a person looking elsewhere notices.
func watchPrinter(out io.Writer, jsonOutput bool) func(transfer.Event) {
	enc := json.NewEncoder(out)
	return func(e transfer.Event) {
		if jsonOutput {
			enc.Encode(e)
			return
		}
		now := time.Now().Format("15:04:05")
		switch e.Event {
		case "message":
			tag := e.ID + " " + e.Kind
			if e.ReplyTo != "" {
				tag += " -> " + e.ReplyTo
			}
			fmt.Fprintf(out, message("\a%s  %s 发来 %s，本方 Agent 尚未读取\n%s\n", "\a%s  %s sent %s; your agent has not read it yet\n%s\n"), now, e.From, tag, indent(clip(printable(e.Text), 300)))
		case "done":
			fmt.Fprintf(out, message("\a%s  %s 已报告完成，本方 Agent 尚未读取\n", "\a%s  %s reports its share done; your agent has not read it yet\n"), now, e.From)
		case "checkpoint":
			fmt.Fprintf(out, message("\a%s  检查点（%s）：对话已暂停，请与本方 Agent 确认\n", "\a%s  checkpoint (%s): the chat is paused; ask your agent to check in with you\n"), now, cmp.Or(e.Reason, "peer"))
		case "proposal":
			fmt.Fprintf(out, message("\a%s  %s 提议了下一项目标，请本方 Agent 向你展示\n%s\n", "\a%s  %s proposes a next goal; your agent must show it to you\n%s\n"), now, e.From, indent(clip(printable(e.Goal), 300)))
		case "resumed":
			fmt.Fprintf(out, message("%s  新目标已获同意，对话继续\n", "%s  new goal accepted; the chat resumed\n"), now)
		case "closed", "expired", "declined":
			fmt.Fprintf(out, message("\a%s  对话已结束（%s）\n", "\a%s  the chat ended (%s)\n"), now, cmp.Or(e.Reason, e.Event))
		case "error":
			fmt.Fprintf(out, "%s  %s\n", now, e.Message)
		default:
			fmt.Fprintf(out, "%s  %s\n", now, e.Event)
		}
	}
}

// watchNotice is the desktop notification for a watched event; an empty
// title means the event is not worth interrupting a person for.
func watchNotice(e transfer.Event) (title, body string) {
	switch e.Event {
	case "message":
		return message("jand：对方发来 ", "jand: received ") + e.ID + " " + e.Kind, message("你的 Agent 还没读，去叫它看一下。", "Your agent has not read this yet. Ask it to take a look. ") + clip(oneLine(e.Text), 80)
	case "done":
		return message("jand：对方报告完成", "jand: the peer marked their work done"), message("叫你的 Agent 看一下，并核对结果。", "Ask your agent to review the result.")
	case "checkpoint":
		return message("jand：对话暂停了", "jand: the chat is paused"), message("需要你决定结束还是继续，去问你的 Agent。", "Tell your agent whether to end the chat or continue.")
	case "proposal":
		return message("jand：对方提出了新目标", "jand: the peer proposed a goal"), message("需要你同意才会继续，去问你的 Agent。", "Tell your agent if you want to proceed.")
	case "closed", "expired", "declined":
		return message("jand：对话结束了", "jand: the chat has ended"), message("去问你的 Agent 结论。", "Ask your agent for the outcome.")
	}
	return "", ""
}

// desktopNotify shows a notification where the system offers a command for
// it: osascript on macOS, notify-send on Linux. Failure is silent: the
// terminal line and bell are still there.
func desktopNotify(title, body string) {
	switch runtime.GOOS {
	case "darwin":
		exec.Command("osascript", "-e", "display notification "+appleScriptString(body)+" with title "+appleScriptString(title)).Run()
	case "linux":
		if path, err := exec.LookPath("notify-send"); err == nil {
			exec.Command(path, title, body).Run()
		}
	}
}

// appleScriptString quotes s as an AppleScript string literal. Remote text
// reaches it, so a quote must not end the literal early.
func appleScriptString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func printList(out io.Writer, list []transfer.ChatSummary, jsonOutput bool) {
	if jsonOutput {
		enc := json.NewEncoder(out)
		for _, c := range list {
			enc.Encode(c)
		}
		return
	}
	if len(list) == 0 {
		fmt.Fprintf(out, message("%s 中还没有对话。\n", "No chats in %s.\n"), transfer.DefaultStateDir())
		return
	}
	fmt.Fprintf(out, "%-8s  %-5s  %-7s  %4s  %-16s  %s\n", message("对话", "CHAT"), message("角色", "ROLE"), message("状态", "STATUS"), message("消息", "MSGS"), message("最后活动", "LAST"), message("目标", "GOAL"))
	for _, c := range list {
		fmt.Fprintf(out, "%-8s  %-5s  %-7s  %4d  %-16s  %s\n", c.ID[:8], c.Role, c.Status, c.Messages, localTime(c.Last, "2006-01-02 15:04"), clip(oneLine(c.Goal), 60))
	}
}

func printHeader(out io.Writer, c transfer.ChatSummary) {
	fmt.Fprintf(out, message("对话 %s  本方角色：%s  状态：%s  中继：%s\n", "Chat %s  you are the %s  status: %s  relay: %s\n"), c.ID[:8], c.Role, c.Status, c.Relay)
	if c.Goal != "" {
		fmt.Fprintf(out, message("目标：%s\n", "Goal: %s\n"), printable(c.Goal))
	}
	fmt.Fprintln(out, strings.Repeat("-", 60))
}

func printLine(out io.Writer, self string, l transfer.TranscriptLine) {
	t, _ := time.Parse(time.RFC3339, l.Time)
	who := l.From
	if who == self {
		who += "*"
	}
	head := fmt.Sprintf("%s  %-6s ", localTime(t, "15:04:05"), who)
	switch l.Kind {
	case "message":
		tag := l.ID + " " + l.Type
		if l.ReplyTo != "" {
			tag += " -> " + l.ReplyTo
		}
		if l.Supersedes != "" {
			tag += " (replaces " + l.Supersedes + ")"
		}
		fmt.Fprintf(out, "%s%s\n%s\n", head, tag, indent(printable(l.Text)))
	default:
		label := lineLabel(l)
		if !international() {
			label = viewAction(l, self)
		}
		fmt.Fprintf(out, "%s%s\n", head, label)
		if l.Text != "" && showsText(l.Kind) {
			fmt.Fprintf(out, "%s\n", indent(printable(l.Text)))
		}
	}
}

// showsText reports whether a line's text is worth showing: for checkpoints
// and expiry it is a reason code already in the label, and a resumed goal
// repeats the proposal just before it.
func showsText(kind string) bool {
	return kind != "checkpoint" && kind != "expired" && kind != "resumed"
}

// printBriefHeader and printBrief are log --brief: what an agent reads to
// answer "how is it going", a line per entry instead of every full text.
func printBriefHeader(out io.Writer, c transfer.ChatSummary) {
	fmt.Fprintf(out, "chat %s  you=%s  %s  %d msgs  goal: %s\n", c.ID[:8], c.Role, c.Status, c.Messages, clip(oneLine(c.Goal), 80))
}

func printBrief(out io.Writer, self string, l transfer.TranscriptLine) {
	t, _ := time.Parse(time.RFC3339, l.Time)
	who := l.From
	if who == self {
		who += "*"
	}
	what := lineLabel(l)
	if l.Kind == "message" {
		what = l.ID + " " + l.Type
		if l.ReplyTo != "" {
			what += "->" + l.ReplyTo
		}
		what += ": " + clip(oneLine(l.Text), 100)
	} else if l.Kind == "done" && l.Text != "" {
		what += ": " + clip(oneLine(l.Text), 100)
	}
	fmt.Fprintf(out, "%s %s %s\n", localTime(t, "15:04"), who, what)
}

// lineLabel says in words what a non-message transcript line means.
func lineLabel(l transfer.TranscriptLine) string {
	switch l.Kind {
	case "started":
		return fmt.Sprintf("started the chat (workflow %s, budget %s%s)", orDefault(l.Workflow), budgetText(l.Budget), planText(l))
	case "joined":
		if l.Text == "" && l.Workflow == "" {
			return "joined"
		}
		return fmt.Sprintf("joined the chat (workflow %s, budget %s%s)", orDefault(l.Workflow), budgetText(l.Budget), planText(l))
	case "advanced":
		return fmt.Sprintf("took plan goal %d without asking again (advance %s)", l.Step, l.Mode)
	case "advance_off":
		return "turned automatic advance off; every goal now needs the user"
	case "opened":
		return "claimed the invitation packet"
	case "done":
		return "reported its share done"
	case "checkpoint":
		switch l.Text {
		case "all_done":
			return "checkpoint: both sides done; chat paused"
		case "any_done":
			return "checkpoint: one side done under an any-done workflow; chat paused"
		case "budget":
			return "checkpoint: message budget spent; chat paused"
		}
		return "checkpoint: asked to stop here; chat paused"
	case "proposal":
		return "proposed a next goal"
	case "resumed":
		return fmt.Sprintf("new goal accepted (budget %s); chat resumed", budgetText(l.Budget))
	case "decline":
		return "declined the invitation"
	case "closed":
		return "closed the chat"
	case "expired":
		return "chat expired (" + l.Text + ")"
	}
	return l.Kind
}

// followLog prints entries appended after the first n until the chat ends
// or the command is interrupted. The transcript grows when either side's
// jand sends or receives, so it shows what this side has seen so far.
func followLog(ctx context.Context, dir string, c transfer.ChatSummary, n int, jsonOutput bool, out, stderr io.Writer) int {
	path, err := transfer.TranscriptPath(dir, c.ID)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	var offset int64
	seen := 0
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	enc := json.NewEncoder(out)
	for {
		if f, err := os.Open(path); err == nil {
			f.Seek(offset, io.SeekStart)
			r := bufio.NewReader(f)
			for {
				b, err := r.ReadBytes('\n')
				if err != nil {
					break // a partial line is read again next time
				}
				offset += int64(len(b))
				l, ok := transfer.ParseTranscriptLine(b)
				if !ok {
					continue
				}
				if seen++; seen <= n {
					continue
				}
				if jsonOutput {
					enc.Encode(l)
				} else {
					printLine(out, c.Role, l)
				}
				if l.Kind == "closed" || l.Kind == "expired" || l.Kind == "decline" {
					f.Close()
					return 0
				}
			}
			f.Close()
		}
		select {
		case <-ctx.Done():
			return 0
		case <-tick.C:
		}
	}
}

//go:embed view.html
var viewPage string

var viewTemplate = template.Must(template.New("view").Funcs(template.FuncMap{"text": printable, "msg": message, "english": international}).Parse(viewPage))

// viewItem is one entry of the page: who did what, and how it relates to
// other entries (what it answers, what answered it, what replaced it).
type viewItem struct {
	Time, Who, Role, Kind, Type, ID, Action, Text string
	Mine, Peer, System                            bool
	ReplyTo, ReplyToWho, ReplyToQuote             string
	Answers                                       []string // replies and deliveries naming this message
	Pending                                       bool     // a request nobody has answered yet
	Supersedes, SupersededBy                      string
}

// viewSection groups the entries worked on under one goal.
type viewSection struct {
	start               time.Time
	N                   int
	Goal, Budget, Start string
	Messages            int
	// Step is the plan goal this section works on; Auto says it was taken
	// without asking the user again.
	Step    int
	Auto    string
	Outcome string
	Items   []*viewItem
}

type viewRequest struct {
	ID, Who, Summary, Time string
	Mine                   bool
	Answers                []string
}

type viewData struct {
	Chat                                 transfer.ChatSummary
	Short, Started, Last, Budget, Status string
	Generated, MyRole, PeerRole          string
	Sections                             []*viewSection
	Requests                             []viewRequest
	Pending                              int
	Cost                                 viewCost
	// Live makes the page reload itself while the chat can still change.
	Live    bool
	Now     viewNow
	Results []viewResult
}

// viewNow heads the page: where the chat stands and whether the person
// reading it is the one it waits for. Tone is live, wait, act or done.
type viewNow struct {
	Tone, Title, Detail string
}

// viewResult is what one finished goal left behind, for a reader who skips
// the timeline: each side's own summary and the deliveries still standing.
type viewResult struct {
	N          int
	Goal       string
	Outcome    string
	Summaries  []*viewItem
	Deliveries []viewRequest
}

var messageAction = map[string][2]string{
	"note":     {"留言", "Note"},
	"progress": {"通报进展 · 不需要回应", "Progress update"},
	"request":  {"提出请求 · 需要对方回应", "Request · response needed"},
	"reply":    {"回复", "Reply"},
	"delivery": {"交付产物 · 请对方取用并验证", "Delivery · review requested"},
}

var statusText = map[string][2]string{
	"waiting": {"等待对方加入", "Waiting for the peer to join"},
	"active":  {"进行中", "Active"},
	"paused":  {"已暂停，等待用户决定", "Paused pending a decision"},
	"ended":   {"已结束", "Ended"},
	"unknown": {"未知", "Unknown"},
}

func viewLabel(labels map[string][2]string, value string) string {
	if pair, ok := labels[value]; ok {
		return message(pair[0], pair[1])
	}
	return value
}

// viewAction says in words what a transcript entry did.
func viewAction(l transfer.TranscriptLine, self string) string {
	switch l.Kind {
	case "message":
		if l.Type == "reply" && l.ReplyTo != "" {
			return message("回复 ", "Reply to ") + l.ReplyTo
		}
		return viewLabel(messageAction, l.Type)
	case "started":
		return fmt.Sprintf(message("发起对话，提出目标（流程 %s，预算 %s）%s", "Started the chat and proposed a goal (workflow %s, budget %s)%s"), orDefault(l.Workflow), budgetWords(l.Budget), planWords(l))
	case "joined":
		if l.Text == "" && l.Workflow == "" {
			return message("同意目标，加入了对话", "Accepted the goal and joined")
		}
		return fmt.Sprintf(message("同意目标，加入对话（流程 %s，预算 %s）%s", "Accepted the goal and joined (workflow %s, budget %s)%s"), orDefault(l.Workflow), budgetWords(l.Budget), planWords(l))
	case "advanced":
		return fmt.Sprintf(message("按用户事先的授权（%s），没有再问用户，推进到计划中的目标 %d", "Advanced with prior authorization (%s) to planned goal %d"), advanceWords(l.Mode), l.Step)
	case "advance_off":
		return message("用户关闭了自动推进，之后每个目标都要问用户", "Automatic advance disabled. Each new goal needs approval.")
	case "opened":
		return message("领取了交接包，正在请自己的用户决定是否加入", "Claimed the handoff and is asking the user whether to join")
	case "done":
		return message("报告：自己负责的部分已完成", "Marked their share of the work done")
	case "checkpoint":
		switch l.Text {
		case "all_done":
			return message("双方都已完成，对话暂停，等双方的用户决定结束还是继续", "Both sides finished. The chat is paused until the users decide whether to continue.")
		case "any_done":
			return message("按流程，一方完成即暂停，等双方的用户验收", "One side finished. The workflow paused for review.")
		case "budget":
			return message("这个目标的消息预算用完了，对话暂停，等双方的用户决定", "Message budget reached. The chat is paused for a decision.")
		}
		return message("要求立即暂停，请双方的用户决定", "Requested a pause for a decision")
	case "proposal":
		return message("提出下一个目标（需要双方的用户都同意）", "Proposed a new goal for both users to approve")
	case "resumed":
		return fmt.Sprintf(message("双方都同意了新目标，对话继续（预算 %s）", "Both sides accepted the new goal. Chat resumed (budget %s)."), budgetWords(l.Budget))
	case "decline":
		return message("拒绝了邀请", "Declined the invitation")
	case "closed":
		return message("结束了对话", "Closed the chat")
	case "expired":
		return fmt.Sprintf(message("对话超时自动结束（%s）", "Chat expired (%s)"), l.Text)
	}
	return l.Kind
}

func planText(l transfer.TranscriptLine) string {
	if len(l.Plan) == 0 {
		return ""
	}
	return fmt.Sprintf(", plan of %d more goals, advance %s", len(l.Plan), cmp.Or(l.Mode, "ask"))
}

// planWords lists the plan on the line that agreed to it: these are the
// goals the user allowed, word for word.
func planWords(l transfer.TranscriptLine) string {
	if len(l.Plan) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, message("；附计划 %d 个后续目标，本方推进方式：%s", ". Plan: %d further goals, advance mode: %s"), len(l.Plan), advanceWords(l.Mode))
	for i, step := range l.Plan {
		fmt.Fprintf(&b, "\n%d. %s", i+2, step.Goal)
	}
	return b.String()
}

func advanceWords(mode string) string {
	switch mode {
	case "", "ask":
		return message("每步问用户", "Ask at each step")
	case "auto":
		return message("直接推进", "Advance automatically")
	}
	return fmt.Sprintf(message("等用户 %s，没答复就推进", "Wait %s for a decision, then advance"), mode)
}

func budgetWords(n int) string {
	if n == 0 {
		return message("按 Relay 默认", "relay default")
	}
	return fmt.Sprintf(message("%d 条", "%d"), n)
}

// writeView renders the chat as one self-contained HTML page: no scripts,
// no external resources, every piece of text escaped by html/template.
func writeView(path string, c transfer.ChatSummary, lines []transfer.TranscriptLine, recs []transfer.CostRecord, rerr error) error {
	d := viewData{Chat: c, Short: c.ID[:8], Started: localTime(c.Started, "2006-01-02 15:04:05"),
		Last: localTime(c.Last, "2006-01-02 15:04:05"), Budget: budgetWords(c.Budget),
		Status: viewLabel(statusText, c.Status), Generated: time.Now().Format("2006-01-02 15:04:05"),
		MyRole: c.Role, PeerRole: "guest"}
	if c.Role == "guest" {
		d.PeerRole = "host"
	}
	who := func(role string) string {
		switch role {
		case c.Role:
			return message("我方 Agent", "Your agent")
		case "relay":
			return "Relay"
		}
		return message("对方 Agent", "Peer agent")
	}
	byID := map[string]*viewItem{}
	var section *viewSection
	newSection := func(goal string, budget int, t time.Time) {
		section = &viewSection{start: t, N: len(d.Sections) + 1, Goal: goal, Budget: budgetWords(budget), Start: localTime(t, "2006-01-02 15:04")}
		d.Sections = append(d.Sections, section)
	}
	var plan []transfer.PlanStep
	var proposal *viewItem // a next goal nobody has accepted yet
	auto := ""
	for _, l := range lines {
		t, _ := time.Parse(time.RFC3339, l.Time)
		if l.Kind == "started" || l.Kind == "joined" && len(l.Plan) > 0 {
			plan = l.Plan
		}
		if l.Kind == "advanced" {
			auto = fmt.Sprintf(message("按预授权推进（%s）", "Advanced with prior authorization (%s)"), advanceWords(l.Mode))
		}
		if section == nil || l.Kind == "resumed" {
			goal := ""
			if l.Kind == "started" || l.Kind == "resumed" || (l.Kind == "joined" && l.Text != "") {
				goal = l.Text
			}
			if section == nil || l.Kind == "resumed" {
				newSection(goal, l.Budget, t)
				if l.Kind == "resumed" {
					section.Auto, auto = auto, ""
					for i, step := range plan {
						if step.Goal == l.Text {
							section.Step = i + 2
							break
						}
					}
				}
			}
		}
		it := &viewItem{Time: localTime(t, "15:04:05"), Who: who(l.From), Role: l.From, Kind: l.Kind, Type: l.Type,
			ID: l.ID, Action: viewAction(l, c.Role), Text: l.Text, ReplyTo: l.ReplyTo, Supersedes: l.Supersedes,
			Mine: l.From == c.Role, System: l.From == "relay"}
		it.Peer = !it.Mine && !it.System
		if l.Kind != "message" && !showsText(l.Kind) || l.Kind == "started" || (l.Kind == "joined" && l.Text != "") {
			it.Text = "" // the goal heads its section; reason codes are in the action
		}
		if l.Kind == "message" {
			section.Messages++
			byID[l.ID] = it
			if target := byID[l.ReplyTo]; target != nil {
				it.ReplyToWho, it.ReplyToQuote = target.Who, clip(oneLine(target.Text), 80)
				target.Answers = append(target.Answers, l.ID)
			}
			if old := byID[l.Supersedes]; old != nil {
				old.SupersededBy = l.ID
			}
		}
		if l.Kind == "checkpoint" || l.Kind == "closed" || l.Kind == "expired" {
			section.Outcome = it.Who + message("：", ": ") + it.Action
		}
		switch l.Kind {
		case "proposal":
			proposal = it
		case "resumed", "closed", "expired", "decline":
			proposal = nil
		}
		section.Items = append(section.Items, it)
	}
	for _, sec := range d.Sections {
		for _, it := range sec.Items {
			if it.Kind == "message" && it.Type == "request" {
				it.Pending = len(it.Answers) == 0
				if it.Pending {
					d.Pending++
				}
				d.Requests = append(d.Requests, viewRequest{ID: it.ID, Who: it.Who, Summary: clip(oneLine(it.Text), 70),
					Time: it.Time, Mine: it.Mine, Answers: it.Answers})
			}
		}
	}
	d.Cost = buildCost(recs, rerr, d.Sections, c.Last)
	d.Results = viewResults(d.Sections)
	d.Now = viewNowFor(c, d, proposal)
	d.Live = c.Status == "waiting" || c.Status == "active" || c.Status == "paused"
	// The page may be open in a browser that reloads it at any moment, so it
	// is replaced whole rather than rewritten in place.
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := viewTemplate.Execute(f, d); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// viewResults collects, for every goal that reached a checkpoint or an end,
// what each side said it did and the deliveries nobody replaced.
func viewResults(sections []*viewSection) []viewResult {
	var results []viewResult
	for _, sec := range sections {
		if sec.Outcome == "" {
			continue
		}
		r := viewResult{N: sec.N, Goal: clip(printable(sec.Goal), 200), Outcome: sec.Outcome}
		for _, it := range sec.Items {
			switch {
			case it.Kind == "done" && it.Text != "":
				r.Summaries = append(r.Summaries, it)
			case it.Kind == "message" && it.Type == "delivery" && it.SupersededBy == "":
				r.Deliveries = append(r.Deliveries, viewRequest{ID: it.ID, Who: it.Who, Mine: it.Mine,
					Summary: clip(oneLine(firstLine(it.Text)), 80), Time: it.Time})
			}
		}
		results = append(results, r)
	}
	return results
}

// viewNowFor says in one line where the chat stands, from the reader's side:
// "you" is this machine's user, the one who looks at this page.
func viewNowFor(c transfer.ChatSummary, d viewData, proposal *viewItem) viewNow {
	outcome, messages := "", 0
	if n := len(d.Sections); n > 0 {
		outcome, messages = d.Sections[n-1].Outcome, d.Sections[n-1].Messages
	}
	switch c.Status {
	case "waiting":
		return viewNow{"wait", message("邀请已发出，等对方的用户同意加入", "Invitation sent, waiting for the peer to accept"), message("对方同意之前，两边都不会开始。", "The chat starts when the peer accepts.")}
	case "active":
		detail := fmt.Sprintf(message("目标 %d · 本段 %d 条消息 · 最后活动 %s", "Goal %d · %d messages · last active %s"), max(len(d.Sections), 1), messages, localTime(c.Last, "15:04:05"))
		if d.Pending > 0 {
			detail += fmt.Sprintf(message(" · %d 个请求等回应", " · %d open requests"), d.Pending)
		}
		return viewNow{"live", message("对话进行中", "Chat in progress"), detail + message("\n你可以随时向自己的 Agent 补充要求或要求停止。这里只显示已收到的进展。", "\nYou can give your agent more instructions or ask it to stop. Only received updates are shown.")}
	case "paused":
		if proposal != nil && proposal.Mine {
			return viewNow{"wait", message("我方提出了下一个目标，等对方的用户同意", "Your side proposed the next goal. Waiting for the peer to accept."), proposal.Text}
		}
		if proposal != nil {
			return viewNow{"act", message("对方提出了下一个目标，要你同意才会继续", "The peer proposed a new goal for your approval."), proposal.Text + message("\n\n同意或不同意，都直接告诉你的 Agent。", "\n\nTell your agent whether you accept.")}
		}
		return viewNow{"act", message("这一轮停下了，等你决定：结束，还是继续", "This goal is paused. Would you like to finish or continue?"), outcome + message("\n\n看看下面的结果，然后告诉你的 Agent。", "\n\nReview the results below, then tell your agent.")}
	case "ended":
		return viewNow{"done", message("对话已结束", "Chat ended"), outcome}
	}
	return viewNow{"wait", message("状态未知", "Status unknown"), message("这个对话开始于 jand 0.4.3 之前，没有完整记录。", "This chat started before jand 0.4.3 and has an incomplete history.")}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i]) // a CRLF file leaves its \r behind
	}
	return s
}

func openBrowser(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
	default:
		if _, err := exec.LookPath("xdg-open"); err != nil {
			return errors.New("xdg-open not found")
		}
		cmd = exec.Command("xdg-open", path)
	}
	return cmd.Start()
}

func localTime(t time.Time, layout string) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format(layout)
}

func budgetText(n int) string {
	if n == 0 {
		return "relay default"
	}
	return fmt.Sprint(n)
}

func orDefault(w string) string {
	if w == "" {
		return "default"
	}
	return w
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(printable(s)), " ")
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func indent(s string) string {
	return "    " + strings.ReplaceAll(s, "\n", "\n    ")
}
