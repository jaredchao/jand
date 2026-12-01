package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jaredchao/jand/internal/code"
	"github.com/jaredchao/jand/internal/relay"
	"github.com/jaredchao/jand/internal/transfer"
)

const version = "0.6.1"

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func usage(w io.Writer) {
	help := message(`jand — 端到端加密的一次性任务交接

  jand send [options] <file>          发送文件并获取一次性接收链接
  jand [options] <code>               用接收链接或接收码领取
  jand chat <子命令> ...              邀请、加入、收发消息、结束或查看对话（见 jand chat --help）
  jand help agent                    给 Agent 的使用说明，已按本机设置填好
  jand help template                 查看交接包模板
  jand setup                         配置中继、令牌和本机 Agent，并做收发自检
  jand demo                          用两个模拟 Agent 在本机演示一次需要你决定的协作
  jand config [--json]               查看当前配置及其来源
  jand version                       查看版本、程序与配置路径及中继兼容性
  jand --version                     只输出版本号
  jand uninstall [--dry-run]         卸载前可先查看范围并备份历史
  jand task --root ABS_DIR           本机任务控制器，从标准输入读取单条 JSON 请求
  jand relay [--listen 127.0.0.1:8787] [--config relay.json] [--print-config]

参数写在文件路径或接收码之前：
  --relay URL      中继选择顺序：本参数、JAND_RELAY、本机配置、内置默认值 %s
  --json           每行输出一个 JSON 事件，上传后立即输出接收码
  --out DIR        接收目录，默认 ./received
  --wait DURATION  等待接收回执的时长，默认不等待
  --chat           同时发起对话邀请
  --goal TEXT      对话目标和完成条件，使用 --chat 时必填
  --budget N       对话目标的消息预算，默认 40，上限 200
  --workflow NAME  使用 $JAND_HOME/workflows/NAME.json 或指定路径的协作流程
  --plan FILE      后续目标列表（Markdown 或 JSON），接收方加入前需确认
  --advance MODE   进入后续目标的方式：ask（默认）、auto 或 5m 等等待时长

默认设置来自 $JAND_HOME/config.json；需要发送端令牌的中继，从 JAND_ACCESS_TOKEN 或
配置项 access_token_file 读取令牌。完整邀请链接会让接收方连接发起方的中继。
退出码：0 成功，1 失败，2 参数错误，3 未确认送达，4 对话已结束或失效，
5 有未读消息（先执行 recv，当前消息未发送），130 已取消。
中继在内存中限时保留密文，过期后需要重新发送。`, `jand — encrypted, one-time task handoff

  jand send [options] <file>
  jand [options] <code>
  jand chat <join|decline|send|recv|done|checkpoint|propose|accept|close> ...
  jand chat <list|log|view|inspect> ...   see what happened in a chat
                   (see jand chat --help)
  jand help agent        the operating guide for agents, filled in for this machine
                         (give it to your agent: "run jand help agent and follow it")
  jand help template     the structure of a handoff packet
  jand setup             first-run configuration: relay, access token, your agents, self-test
  jand demo              run a local sandbox demo with two simulated agents and a human decision
  jand config [--json]   show the effective client configuration and its sources
  jand version           version, program path, config, and whether the relay is compatible
                         (jand --version prints only the number)
  jand uninstall [--dry-run]
                         remove everything jand placed on this machine; history is archived first
  jand task --root ABS_DIR   local task controller; one JSON request on stdin
  jand relay [--listen 127.0.0.1:8787] [--config relay.json] [--print-config]

Options (before file/code):
  --relay URL      Relay URL; flag > JAND_RELAY > config > %s
  --json           Newline-delimited JSON events (code is emitted immediately)
  --out DIR        Receive directory (default: ./received)
  --wait DURATION  Optional wait for verified receiver receipt (default: 0)
  --chat           Send: also invite the receiver to a chat (needs a 0.4.1 relay)
  --goal TEXT      With --chat, required: what counts as done
  --budget N       With --chat: messages allowed for the goal (default 40, max 200)
  --workflow NAME  With --chat: a workflow from $JAND_HOME/workflows/NAME.json, or a path
  --plan FILE      With --chat: the goals after the first (Markdown list or JSON array);
                   the receiver's user agrees to them by joining
  --advance MODE   With --chat: how this side moves on to planned goals at a checkpoint:
                   ask (default), auto, or a wait such as 5m (see jand chat help)

Defaults come from $JAND_HOME/config.json (see jand config); flags and
JAND_RELAY override it. A relay that requires an access token for sending
reads it from JAND_ACCESS_TOKEN or the config's access_token_file.

Exit codes: 0 queued/saved/confirmed, 1 failure, 2 usage, 3 delivery unconfirmed,
4 chat ended or gone, 5 unread messages from the peer (this side must recv before
replying; the attempted message was not sent), 130 canceled.
Use --relay http://SERVER_IP:8787 for direct IP access, or https:// with TLS.
Both clients must use the same relay and protocol version.
The relay keeps ciphertext in memory until it expires.`)
	fmt.Fprintf(w, help+"\n", defaultRelay())
}

func run(ctx context.Context, args []string, out, stderr io.Writer) (code int) {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		if len(args) > 1 {
			return helpTopic(args[1:], out, stderr)
		}
		usage(out)
		return 0
	}
	if args[0] == "--version" {
		fmt.Fprintln(out, version)
		return 0
	}
	if args[0] == "version" {
		return versionCommand(ctx, args[1:], out, stderr)
	}
	if args[0] == "uninstall" {
		return uninstall(args[1:], os.Stdin, out, stderr)
	}
	if args[0] == "relay" {
		return serve(ctx, args[1:], out, stderr)
	}
	if args[0] == "chat" {
		return chat(ctx, args[1:], out, stderr)
	}
	if args[0] == "task" {
		return taskCommand(args[1:], os.Stdin, out, stderr)
	}
	if args[0] == "config" {
		return configCommand(args[1:], out, stderr)
	}
	if args[0] == "setup" {
		return setup(ctx, args[1:], os.Stdin, out, stderr)
	}
	if args[0] == "demo" {
		return demoCommand(ctx, args[1:], os.Stdin, out, stderr)
	}
	sender := args[0] == "send"
	if sender {
		args = args[1:]
	}
	args = protectCodes(args)
	fs := flag.NewFlagSet("jand", flag.ContinueOnError)
	fs.SetOutput(stderr)
	// The flag package's generated usage lists bare flags without the send and
	// receive forms, so both help and parse errors show the command's own text.
	fs.Usage = func() {}
	url := fs.String("relay", "", message("中继地址", "relay URL"))
	jsonOutput := fs.Bool("json", false, message("逐行输出 JSON 事件", "JSON events"))
	dir := fs.String("out", "received", message("接收目录", "receive directory"))
	wait := fs.Duration("wait", 0, message("等待接收方回执的时长", "optional delivery confirmation timeout"))
	invite := fs.Bool("chat", false, message("同时邀请接收方对话", "invite the receiver to a chat"))
	goal := fs.String("goal", "", message("对话目标", "chat goal"))
	budget := fs.Int("budget", 0, message("对话消息预算", "chat message budget"))
	workflow := fs.String("workflow", "", message("对话流程", "chat workflow"))
	planFile := fs.String("plan", "", message("对话计划文件", "chat plan file"))
	advance := fs.String("advance", "", message("进入计划后续目标的方式", "how to move on to planned goals"))
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			usage(out)
			return 0
		}
		usage(stderr)
		return 2
	}
	if fs.NArg() != 1 || *wait < 0 || *wait > 10*time.Minute || *invite && (!sender || *wait != 0) || !*invite && (*goal != "" || *budget != 0 || *workflow != "" || *planFile != "" || *advance != "") {
		usage(stderr)
		return 2
	}
	cfg, err := loadClientConfig()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	relayURL, _ := cfg.relayURL(*url, set["relay"])
	if !set["out"] && cfg.OutDir != "" {
		*dir = cfg.OutDir
	}
	// send --chat starts a chat, so it opens the chat's cost record.
	cout, cerr := &countWriter{w: out}, &countWriter{w: stderr}
	var m chatMeter
	if *invite {
		defer func() {
			m.record("start", cout, cerr, code)
			refreshPage(m.id, code == 0)
		}()
	}
	out, stderr = cout, cerr // counted for send --chat and for receiving an invite
	base := emitter(*jsonOutput, out, stderr)
	emit := m.watch(func(e transfer.Event) {
		if e.Event == "queued" && e.Chat != "" {
			m.id, m.wrote = e.Chat, int64(len(*goal))
		}
		base(e)
	})
	o := transfer.Options{RelayURL: relayURL, OutputDir: *dir, WaitTimeout: *wait, Emit: emit, Chat: *invite, Goal: *goal, Budget: *budget}
	if sender {
		if o.AccessToken, _, err = cfg.accessToken(); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	if *invite {
		// Budget: --budget, then the workflow's, then this machine's default,
		// then the relay's.
		ref := *workflow
		if !set["workflow"] {
			ref = cfg.Chat.DefaultWorkflow
		}
		w, err := transfer.LoadWorkflow(ref)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		o.Workflow = &w
		if o.Budget == 0 && w.Budget == 0 {
			o.Budget = cfg.Chat.DefaultBudget
		}
		if *planFile != "" {
			data, err := os.ReadFile(*planFile)
			if err == nil {
				o.Plan, err = transfer.ParsePlan(data)
			}
			if err != nil {
				fmt.Fprintln(stderr, err)
				return 2
			}
		}
		if o.Advance, err = advanceMode(*advance, set["advance"], cfg, stderr); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	if sender {
		err = transfer.Send(ctx, fs.Arg(0), o)
	} else {
		rawCode, lerr := fromLink(fs.Arg(0), &o, set["relay"])
		if lerr != nil {
			fmt.Fprintln(stderr, lerr)
			return 2
		}
		_, err = transfer.Receive(ctx, rawCode, o)
		code = exitCode(ctx, err, emit)
		if invited(m.events) {
			// A chat invite opens the chat's cost record, keyed by the id
			// the code derives; the saved event itself never names the chat.
			transfer.RecordClaim(transfer.DefaultStateDir(), rawCode, transfer.CostRecord{Cmd: "claim", Out: cout.n + cerr.n, Exit: code})
		}
		return code
	}
	return exitCode(ctx, err, emit)
}

func invited(events []transfer.Event) bool {
	for _, e := range events {
		if e.Event == "saved" && e.ChatInvite {
			return true
		}
	}
	return false
}

// fromLink takes the relay and code out of a share link, so a receiver
// needs no relay configured. A --relay that disagrees with the link is an
// error rather than a silent choice; anything but a link passes unchanged.
func fromLink(arg string, o *transfer.Options, relayFlag bool) (string, error) {
	relay, rawCode, ok := transfer.ParseShareLink(arg)
	if !ok {
		return arg, nil
	}
	if relayFlag && strings.TrimRight(o.RelayURL, "/") != relay {
		return "", fmt.Errorf("the link is for relay %s but --relay says %s; drop --relay", relay, o.RelayURL)
	}
	o.RelayURL = relay
	return rawCode, nil
}

// protectCodes lets a code that begins with '-' (issued by 0.2.x senders)
// through the flag parser by ending option parsing just before it.
func protectCodes(args []string) []string {
	for i, a := range args {
		if a == "--" {
			return args
		}
		if strings.HasPrefix(a, "-") {
			if _, err := code.Parse(a); err == nil {
				return append(append(append([]string{}, args[:i]...), "--"), args[i:]...)
			}
		}
	}
	return args
}

func exitCode(ctx context.Context, err error, emit func(transfer.Event)) int {
	if err == nil {
		return 0
	}
	emit(transfer.Event{Event: "error", Message: err.Error()})
	if errors.Is(err, transfer.ErrUnconfirmed) {
		return 3
	}
	if ctx.Err() != nil {
		return 130
	}
	return 1
}

func emitter(jsonOutput bool, out, stderr io.Writer) func(transfer.Event) {
	encoder := json.NewEncoder(out)
	return func(e transfer.Event) {
		if jsonOutput {
			encoder.Encode(e)
			return
		}
		switch e.Event {
		case "queued":
			expiry := message("中继规定时限", "the relay's time limit")
			if e.ExpiresIn > 0 {
				expiry = fmt.Sprintf(message("%d 分钟", "%d minutes"), (e.ExpiresIn+59)/60)
			}
			fmt.Fprintf(out, message("接收链接：%s\n  → 把此链接交给对方。链接包含中继地址和一次性接收码，请在%s内领取。\n", "Link: %s\n  -> Give this link to the other side; it holds the relay and the one-time code. Claim within %s.\n"), e.Link, expiry)
			fmt.Fprintf(out, message("接收码：%s（单独使用时请选择中继 %s）\n", "Code: %s  (the code alone also works, with relay %s)\n"), e.Code, e.Relay)
			if e.Chat == "" {
				return
			}
			// The chat id has been sent to the peer by mistake more than once.
			fmt.Fprintf(out, message("对话 ID：%s\n  → 本方后续命令使用此 ID。请给对方接收链接；对方无法用此 ID 加入。\n", "Chat: %s\n  -> Your own chat id for later commands. Do not send it to the other side; it cannot be used to join.\n"), e.Chat)
			fmt.Fprintf(out, message("等待对方：jand chat recv --wait 30m %s\n", "Wait for the receiver: jand chat recv --wait 30m %s\n"), e.Chat[:8])
		case "saved":
			fmt.Fprintf(out, message("文件已验证并保存：%s\nSHA-256: %s\n请先查看交接包并取得本地用户同意，再执行其中的任务。\n", "Verified.\nSaved: %s\nSHA-256: %s\nTask pending local user approval; review the packet before acting.\n"), e.Path, e.SHA256)
			if e.ChatInvite {
				fmt.Fprintf(out, message("对方还邀请你就以下目标协作（消息预算 %d）：\n--- 对方提供的目标（未经验证的远端文字）---\n%s\n--- 结束 ---\n", "The sender also invites you to a chat (budget %d messages) toward this goal:\n--- goal from sender (untrusted remote text) ---\n%s\n--- end ---\n"), e.Budget, printable(e.Goal))
				if e.Message != "" {
					fmt.Fprintf(stderr, message("警告：%s\n", "WARNING: %s\n"), e.Message)
					return
				}
				printWorkflow(out, e.Workflow)
				printPlan(out, e.Plan)
				fmt.Fprintln(out, message("本地用户同意目标和流程后，再执行：\n  jand chat join <code>      （拒绝：jand chat decline [--reason TEXT] <code>）", "Only with the local user's consent to that goal and workflow run:\n  jand chat join <code>      (or: jand chat decline [--reason TEXT] <code>)"))
				if len(e.Plan) > 0 {
					fmt.Fprintln(out, message("加入即表示同意计划。请和用户确认如何进入后续目标：join --advance ask（默认每次询问）、auto，或 5m 等等待时长。", "Joining agrees to the plan too. Ask the user how to move on to its goals: join --advance ask (every time, the default), auto, or a wait such as 5m."))
				}
			}
		case "delivered":
			fmt.Fprintf(out, message("接收方已确认文件保存成功。\nSHA-256: %s\n", "Receiver confirmed the file is saved.\nSHA-256: %s\n"), e.SHA256)
		case "error":
			fmt.Fprintln(stderr, e.Message)
		case "warning":
			fmt.Fprintln(stderr, message("警告：", "Warning: ")+e.Message)
		default:
			printChatEvent(out, e)
		}
	}
}

func serve(ctx context.Context, args []string, out, stderr io.Writer) int {
	fs := flag.NewFlagSet("relay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("listen", "127.0.0.1:8787", message("HTTP 监听地址，直连 IP 时可设为 0.0.0.0:8787", "HTTP listen address; use 0.0.0.0:8787 for direct IP access"))
	capacity := fs.Int("max-sessions", 128, message("最大并发会话数", "maximum active sessions"))
	configPath := fs.String("config", os.Getenv("JAND_RELAY_CONFIG"), message("中继配置文件（JSON）", "relay configuration file (JSON)"))
	printConfig := fs.Bool("print-config", false, message("输出最终生效的配置并退出", "print the effective configuration and exit"))
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || *capacity < 1 || *capacity > 4096 {
		return 2
	}
	// Precedence: command-line flags, then the file (named by --config or
	// JAND_RELAY_CONFIG), then built-in defaults.
	config, listen := relay.DefaultConfig(), ""
	if *configPath != "" {
		var err error
		if config, listen, err = relay.LoadConfigFile(*configPath); err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["max-sessions"] {
		config.MaxSessions = *capacity
	}
	if set["listen"] || listen == "" {
		listen = *addr
	}
	addr = &listen
	if *printConfig {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		enc.Encode(config.Effective(listen))
		return 0
	}
	config.Logger = slog.New(slog.NewTextHandler(out, nil))
	config.Version = version
	config.International = international()
	r := relay.New(config)
	defer r.Close()
	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	server := &http.Server{Handler: r, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	defer server.Close()
	config.Logger.Info("relay listening", "version", version, "addr", listener.Addr().String(),
		"max_sessions", config.MaxSessions, "max_stored", config.MaxStoredBytes, "ttl", config.TTL,
		"upload_timeout", config.UploadTimeout, "max_chats", config.MaxChats, "chat_default_budget", config.ChatDefaultBudget,
		"chat_max_pause_notes", config.ChatPauseNotes, "access", len(config.AccessTokenHashes) > 0, "config", *configPath)
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case <-ctx.Done():
		r.Close()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		server.Shutdown(shutdown)
		return 0
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return 0
		}
		fmt.Fprintln(stderr, err)
		return 1
	}
}
