package render

import (
	"strings"

	"csgclaw/internal/diagnostics"
)

func processExitMessage(exit *diagnostics.ProcessExit) [2]string {
	zh, en := "Codex 进程意外退出，原因尚未确定", "Codex exited unexpectedly for an unknown reason"
	switch exit.Reason {
	case "rust_panic":
		zh, en = "Codex 进程因内部异常（Rust panic）退出", "Codex exited after an internal error (Rust panic)"
	case "allocation_failed":
		zh, en = "Codex 进程退出前发生内存分配失败", "A memory allocation failed before Codex exited"
	case "access_violation":
		zh, en = "Codex 进程因非法内存访问退出", "Codex exited after an invalid memory access"
	case "missing_dll":
		zh, en = "Codex 未能加载所需的 Windows 动态链接库", "Codex could not load a required Windows DLL"
	case "stack_overflow":
		zh, en = "Codex 进程发生栈溢出", "Codex encountered a stack overflow"
	case "heap_corruption":
		zh, en = "系统检测到 Codex 进程堆损坏", "The system detected heap corruption in Codex"
	case "killed":
		zh, en = "Codex 进程被强制终止，具体原因未知", "Codex was forcibly terminated for an unknown reason"
	case "terminated", "signal":
		zh, en = "Codex 进程收到终止信号", "Codex received a termination signal"
	case "bus_error":
		zh, en = "Codex 进程发生总线错误", "Codex encountered a bus error"
	case "aborted":
		zh, en = "Codex 进程异常中止", "Codex aborted"
	case "early_exit":
		zh, en = "Codex 进程已退出，本轮尚未完成", "Codex exited before this turn finished"
	case "stop_requested":
		zh, en = "CSGClaw 已请求关闭 Codex 进程，本轮未完成", "CSGClaw requested a Codex shutdown before this turn finished"
	case "heartbeat_timeout":
		zh, en = "Codex 进程连续三次未响应健康检查，CSGClaw 已请求重启", "Codex missed three health checks. CSGClaw requested a restart"
	case "protocol_closed":
		zh, en = "CSGClaw 与 Codex 的通信中断，进程已停止", "Communication with Codex was lost and the process stopped"
	}
	if exit.Status != "" {
		z, e := "退出码 ", "exit code "
		if strings.HasPrefix(exit.Status, "SIG") || exit.Reason == "signal" {
			z, e = "", ""
		}
		zh += "（" + z + exit.Status + "）"
		en += " (" + e + exit.Status + ")"
	}
	return [2]string{zh + "。请核对已完成的操作，再继续未完成的部分。", en + ". Check completed actions before continuing with the remaining work."}
}
