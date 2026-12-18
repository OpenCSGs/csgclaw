#!/usr/bin/env python3
"""Portable helper for the consolidated CSGClaw skill.

Commands
--------
  bootstrap        Find/launch CSGClaw, wait for the service, then init/doctor.
  init             Detect CLI/version/service once and write a state cache.
  state            Print the cached state without probing the machine.
  doctor           Health check using the cache (``--refresh`` to re-probe).
  resolve          Find agents/rooms/participants/teams/templates by name or ID.
  wait-agent       Wait until an agent reports runtime.state=running.
  preflight-agent  Check agents (or a whole team) are runnable before tasks.
  monitor-task     Poll a task with backoff and classify transient/provider failures.
  verify-task      Verify task/room GUI-visibility prerequisites after creation.
  rooms            Cache room list once and query lightweight summaries.
  chat             Send/follow a room with incremental message polling.
  run              Run csgclaw-cli with global flags in the correct position.

The script uses only the Python standard library, works on macOS/Linux/Windows,
never prints tokens, and does not assume a specific user home or endpoint.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, NoReturn

SCHEMA = 5
DEFAULT_TTL_SECONDS = 7 * 24 * 60 * 60
LIST_ARGS = {
    "agent": ["agent", "list"],
    "room": ["room", "list"],
    "participant": ["participant", "list"],
    "team": ["team", "list"],
    "template": ["template", "list"],
}


# --------------------------------------------------------------------------
# Platform / cache helpers
# --------------------------------------------------------------------------
def is_windows() -> bool:
    return os.name == "nt" or sys.platform.startswith("win")


def state_dir() -> Path:
    """Return the per-platform cache directory for this skill."""
    override = os.environ.get("CSGCLAW_SKILL_STATE_DIR")
    if override:
        return Path(override).expanduser()
    home = Path.home()
    if sys.platform == "darwin":
        return home / "Library" / "Caches" / "csgclaw-skill"
    if is_windows():
        base = os.environ.get("LOCALAPPDATA") or str(home / "AppData" / "Local")
        return Path(base) / "CSGClawSkill" / "Cache"
    xdg = os.environ.get("XDG_CACHE_HOME")
    return (Path(xdg).expanduser() if xdg else home / ".cache") / "csgclaw-skill"


def cache_path(name: str, endpoint: str | None, token: str | None) -> Path:
    # Mirror CLI argument precedence. Never reuse a legacy unscoped cache.
    scope = [endpoint or os.environ.get("CSGCLAW_BASE_URL", ""),
             token or os.environ.get("CSGCLAW_ACCESS_TOKEN", ""),
             os.environ.get("CSGCLAW_CALLER_AGENT_ID", "")]
    key = hashlib.sha256(json.dumps(scope).encode()).hexdigest()
    return state_dir() / f"{name}-{key}.json"


def state_path(endpoint: str | None = None, token: str | None = None) -> Path:
    return cache_path("state", endpoint, token)


def ttl_seconds() -> int:
    raw = os.environ.get("CSGCLAW_SKILL_STATE_TTL", "")
    if not raw:
        return DEFAULT_TTL_SECONDS
    try:
        return max(0, int(float(raw)))
    except ValueError:
        return DEFAULT_TTL_SECONDS


def read_state(endpoint: str | None = None, token: str | None = None) -> dict[str, Any] | None:
    path = state_path(endpoint, token)
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError):
        return None
    return data if isinstance(data, dict) else None


def write_private_json(path: Path, data: dict[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp = tempfile.mkstemp(prefix=".state-", suffix=".json", dir=str(path.parent))
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            json.dump(data, handle, ensure_ascii=False, indent=2)
            handle.write("\n")
        os.replace(tmp, path)
    finally:
        if os.path.exists(tmp):
            os.unlink(tmp)


def write_state(state: dict[str, Any], endpoint: str | None, token: str | None) -> None:
    try:
        write_private_json(state_path(endpoint, token), state)
    except OSError:
        # A read-only home must not break the actual command.
        pass


def state_age_seconds(state: dict[str, Any]) -> float | None:
    raw = state.get("checked_at_epoch")
    if isinstance(raw, (int, float)):
        return max(0.0, time.time() - float(raw))
    return None


def print_json(value: Any) -> None:
    print(json.dumps(value, ensure_ascii=False, indent=2))


def die(message: str, code: int = 2) -> NoReturn:
    print_json({"ok": False, "error": message})
    raise SystemExit(code)


# --------------------------------------------------------------------------
# CLI discovery
# --------------------------------------------------------------------------
def executable_ok(path: Path) -> bool:
    if not path.is_file():
        return False
    return is_windows() or os.access(path, os.X_OK)


def file_signature(path: str) -> dict[str, Any]:
    """Cheap local stat used to notice a CLI upgrade without probing the service."""
    try:
        stat = Path(path).expanduser().stat()
    except OSError:
        return {}
    return {"cli_mtime": int(stat.st_mtime), "cli_size": stat.st_size}


def cli_candidates() -> list[str]:
    """Portable candidates, most explicit first."""
    candidates = [
        os.environ.get("CSGCLAW_CLI", ""),
        shutil.which("csgclaw-cli") or "",
        shutil.which("csgclaw-cli.exe") or "",
    ]
    home = Path.home()
    if sys.platform == "darwin":
        candidates += [
            "/Applications/CSGClaw.app/Contents/Resources/backend/csgclaw/bin/csgclaw-cli",
            str(home / "Applications" / "CSGClaw.app" / "Contents" / "Resources" / "backend" / "csgclaw" / "bin" / "csgclaw-cli"),
        ]
    elif is_windows():
        for env_name, tail in (
            ("LOCALAPPDATA", ("Programs", "CSGClaw", "csgclaw-cli.exe")),
            ("ProgramFiles", ("CSGClaw", "csgclaw-cli.exe")),
            ("ProgramFiles(x86)", ("CSGClaw", "csgclaw-cli.exe")),
        ):
            base = os.environ.get(env_name)
            if base:
                candidates.append(str(Path(base).joinpath(*tail)))
        candidates.append(str(home / "AppData" / "Local" / "Programs" / "CSGClaw" / "csgclaw-cli.exe"))
    else:
        candidates += [
            "/opt/csgclaw/bin/csgclaw-cli",
            "/usr/local/bin/csgclaw-cli",
            "/usr/bin/csgclaw-cli",
            str(home / ".local" / "bin" / "csgclaw-cli"),
        ]
    return candidates


def find_cli_optional(use_cache: bool = True, *, endpoint: str | None = None, token: str | None = None) -> str | None:
    """Return an executable CLI path, or None when nothing is found.

    An explicit ``CSGCLAW_CLI`` always wins over the cached path, so a newer
    CLI (or a build matching the running service) takes effect immediately.
    """
    explicit = os.environ.get("CSGCLAW_CLI", "").strip()
    if explicit:
        path = Path(explicit).expanduser()
        if executable_ok(path):
            return str(path)
    if use_cache:
        state = read_state(endpoint, token)
        if state and state.get("schema") == SCHEMA:
            cached = state.get("cli")
            if isinstance(cached, str) and cached:
                path = Path(cached).expanduser()
                if executable_ok(path):
                    return str(path)
    for candidate in cli_candidates():
        if not candidate:
            continue
        path = Path(candidate).expanduser()
        if executable_ok(path):
            return str(path)
    return None


def find_cli(use_cache: bool = True, *, endpoint: str | None = None, token: str | None = None) -> str:
    """Return an executable CLI path; CSGCLAW_CLI wins, then cached, then candidates."""
    path = find_cli_optional(use_cache, endpoint=endpoint, token=token)
    if path:
        return path
    die(
        "未找到 csgclaw-cli。请设置 CSGCLAW_CLI 指向可执行文件，或把 csgclaw-cli 加入 PATH；"
        "桌面版也可以从应用安装目录定位。macOS/Linux 需要可执行权限，Windows 使用 .exe。"
    )


def app_candidates() -> list[str]:
    """Portable CSGClaw desktop app candidates. Never assume one install path."""
    candidates = [os.environ.get("CSGCLAW_APP", "")]
    home = Path.home()
    if sys.platform == "darwin":
        candidates += [
            "/Applications/CSGClaw.app",
            str(home / "Applications" / "CSGClaw.app"),
        ]
    elif is_windows():
        for env_name, tail in (
            ("LOCALAPPDATA", ("Programs", "CSGClaw", "CSGClaw.exe")),
            ("ProgramFiles", ("CSGClaw", "CSGClaw.exe")),
            ("ProgramFiles(x86)", ("CSGClaw", "CSGClaw.exe")),
        ):
            base = os.environ.get(env_name)
            if base:
                candidates.append(str(Path(base).joinpath(*tail)))
        candidates.append(str(home / "AppData" / "Local" / "Programs" / "CSGClaw" / "CSGClaw.exe"))
    else:
        candidates += [
            "/opt/csgclaw/csgclaw",
            "/usr/local/bin/csgclaw",
            str(home / ".local" / "bin" / "csgclaw"),
            str(home / "Applications" / "CSGClaw.AppImage"),
        ]
    return candidates


def find_app() -> str | None:
    """Return the first existing desktop app path, if any."""
    for candidate in app_candidates():
        if not candidate:
            continue
        path = Path(candidate).expanduser()
        if path.exists():
            return str(path)
    return None


def launch_app(path: str) -> None:
    """Launch the desktop app without waiting for it."""
    if sys.platform == "darwin":
        subprocess.Popen(
            ["open", path],
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            start_new_session=True,
        )
        return
    if is_windows():
        starter = getattr(os, "startfile", None)
        if callable(starter):
            starter(path)
            return
        subprocess.Popen([path], close_fds=True)
        return
    subprocess.Popen(
        [path],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        start_new_session=True,
    )


def try_launch_app(path: str) -> str | None:
    """Launch the app and return an error string, or None on success."""
    try:
        launch_app(path)
        return None
    except OSError as exc:
        return str(exc)


def base_command(cli: str, args: list[str], output: str | None, endpoint: str | None) -> list[str]:
    command = [cli]
    if endpoint:
        command += ["--endpoint", endpoint]
    if output:
        command += ["-o", output]
    command += args
    return command


def run_cli(
    args: list[str],
    *,
    output: str | None = "json",
    endpoint: str | None = None,
    token: str | None = None,
    timeout: float = 120,
    raise_timeout: bool = False,
    cli: str | None = None,
) -> subprocess.CompletedProcess[str]:
    executable = cli or find_cli(endpoint=endpoint, token=token)
    command = base_command(executable, args, output, endpoint)
    env = os.environ.copy()
    if token:
        env["CSGCLAW_ACCESS_TOKEN"] = token
    try:
        return subprocess.run(
            command,
            text=True,
            encoding="utf-8",
            errors="replace",
            capture_output=True,
            timeout=timeout,
            env=env,
            shell=False,
        )
    except subprocess.TimeoutExpired:
        if raise_timeout:
            raise
        die(f"命令超时（{timeout}s）：{' '.join(args)}", 3)
    except OSError as exc:
        die(f"无法执行 csgclaw-cli：{exc}", 3)


def parse_json(text: str) -> Any:
    text = (text or "").strip()
    return json.loads(text) if text else None


def normalize_items(value: Any) -> list[dict[str, Any]]:
    if isinstance(value, list):
        return [item for item in value if isinstance(item, dict)]
    if isinstance(value, dict):
        for key in ("items", "data", "results"):
            if isinstance(value.get(key), list):
                return [item for item in value[key] if isinstance(item, dict)]
        return [value]
    return []


def agent_state(item: dict[str, Any]) -> str:
    runtime = item.get("runtime")
    if isinstance(runtime, dict):
        state = runtime.get("state")
        if isinstance(state, str) and state:
            return state
    for key in ("status", "state"):
        value = item.get(key)
        if isinstance(value, str) and value:
            return value
    return "unknown"


# --------------------------------------------------------------------------
# State / init
# --------------------------------------------------------------------------
def build_state(
    endpoint: str | None,
    token: str | None,
    from_arg: bool = False,
    cli: str | None = None,
) -> dict[str, Any]:
    cli = cli or find_cli(use_cache=False)
    endpoint = endpoint or os.environ.get("CSGCLAW_BASE_URL")
    app = find_app()
    state: dict[str, Any] = {
        "schema": SCHEMA,
        "platform": sys.platform,
        "python": sys.version.split()[0],
        "cli": cli,
        "app": app or "",
        "app_found": bool(app),
        **file_signature(cli),
        "endpoint": endpoint,
        "endpoint_source": "argument" if from_arg else ("env" if endpoint else "cli-default"),
        "token_env": bool(os.environ.get("CSGCLAW_ACCESS_TOKEN")),
        "service_ok": False,
        "checked_at": datetime.now(timezone.utc).isoformat(timespec="seconds"),
        "checked_at_epoch": time.time(),
        "ttl_seconds": ttl_seconds(),
        "state_path": str(state_path(endpoint, token)),
    }
    version = run_cli(["--version"], output=None, cli=cli, timeout=30)
    state["cli_version"] = (version.stdout or version.stderr).strip()
    if version.returncode != 0:
        state["error"] = "无法读取 csgclaw-cli --version"
        return state

    # Lightweight probes only. Never call `room list` here: it inlines every message and
    # reaches ~100 MB with a few hundred rooms, and bootstrap/doctor may run it repeatedly.
    counts = {}
    for key, list_args in (("participant_count", LIST_ARGS["participant"]), ("agent_count", LIST_ARGS["agent"])):
        proc = run_cli(list_args, endpoint=endpoint, token=token, cli=cli, timeout=45)
        if proc.returncode != 0:
            state["error"] = f"{' '.join(list_args)} 失败：{(proc.stderr or proc.stdout).strip()[:500]}"
            return state
        try:
            counts[key] = len(normalize_items(parse_json(proc.stdout)))
        except json.JSONDecodeError:
            state["error"] = f"{' '.join(list_args)} 返回了非 JSON"
            return state
    state.update(counts)
    # Room totals come from the `rooms` index cache when it exists (cheap); never from a fresh `room list`.
    cached_rooms, room_meta = load_room_index(endpoint, token)
    if room_meta:
        state["room_count"] = len(cached_rooms)
        state["room_count_source"] = "rooms-index-cache"
    else:
        state["room_count_source"] = "unknown (run rooms --refresh)"
    state["service_ok"] = True
    return state


def ensure_state(refresh: bool, endpoint: str | None, token: str | None, from_arg: bool = False) -> tuple[dict[str, Any], bool]:
    """Return (state, cached). Rebuild when stale, missing, mismatched or forced."""
    if not refresh:
        state = read_state(endpoint, token)
        age = state_age_seconds(state) if state else None
        if (
            state
            and state.get("schema") == SCHEMA
            and state.get("service_ok")
            and age is not None
            and age < ttl_seconds()
            and (not endpoint or endpoint == state.get("endpoint"))
        ):
            cli = state.get("cli")
            explicit = os.environ.get("CSGCLAW_CLI", "").strip()
            explicit_mismatch = False
            if explicit:
                explicit_path = Path(explicit).expanduser()
                if executable_ok(explicit_path) and cli != str(explicit_path):
                    explicit_mismatch = True
            if not explicit_mismatch and isinstance(cli, str) and executable_ok(Path(cli).expanduser()):
                signature = file_signature(cli)
                if (
                    signature.get("cli_mtime") == state.get("cli_mtime")
                    and signature.get("cli_size") == state.get("cli_size")
                ):
                    return state, True
    state = build_state(endpoint, token, from_arg=from_arg)
    write_state(state, endpoint, token)
    return state, False


def cmd_init(args: argparse.Namespace) -> int:
    state, _ = ensure_state(True, args.endpoint, args.token, from_arg=bool(args.endpoint))
    print_json({"ok": bool(state.get("service_ok")), **state})
    return 0 if state.get("service_ok") else 1


def wait_for_cli(timeout: float) -> str | None:
    deadline = time.monotonic() + max(0.0, timeout)
    while True:
        cli = find_cli_optional(use_cache=False)
        if cli:
            return cli
        if time.monotonic() >= deadline:
            return None
        time.sleep(2)


def wait_for_service(
    cli: str,
    endpoint: str | None,
    token: str | None,
    timeout: float,
) -> dict[str, Any]:
    deadline = time.monotonic() + max(0.0, timeout)
    state = build_state(endpoint, token, from_arg=bool(endpoint), cli=cli)
    while not state.get("service_ok") and time.monotonic() < deadline:
        time.sleep(3)
        state = build_state(endpoint, token, from_arg=bool(endpoint), cli=cli)
    return state


def cmd_bootstrap(args: argparse.Namespace) -> int:
    """Make an external Agent ready: locate CLI/app, launch if needed, then init."""
    app = find_app()
    cli = find_cli_optional(use_cache=False)
    launched = False

    if not cli and app and not args.no_launch:
        launch_error = try_launch_app(app)
        if launch_error:
            print_json({
                "ok": False,
                "error": f"启动 CSGClaw 桌面版失败：{launch_error}",
                "app": app,
                "hint": "请手动启动桌面版，或用 CSGCLAW_APP/CSGCLAW_CLI 指定正确路径。",
            })
            return 3
        launched = True
        cli = wait_for_cli(args.wait)

    if not cli:
        print_json({
            "ok": False,
            "error": "未找到 csgclaw-cli",
            "app": app or "",
            "launched": launched,
            "hint": "请确认已安装 CSGClaw 桌面版并登录；或用 CSGCLAW_CLI/CSGCLAW_APP 指定路径。",
        })
        return 2

    state = build_state(args.endpoint, args.token, from_arg=bool(args.endpoint), cli=cli)
    launch_error: str | None = None
    if not state.get("service_ok") and app and not args.no_launch and not launched:
        launch_error = try_launch_app(app)
        if launch_error is None:
            launched = True
            state = wait_for_service(cli, args.endpoint, args.token, args.wait)
    elif not state.get("service_ok") and launched:
        state = wait_for_service(cli, args.endpoint, args.token, args.wait)

    write_state(state, args.endpoint, args.token)
    payload = {
        "ok": bool(state.get("service_ok")),
        "launched": launched,
        "app": app or "",
        **state,
    }
    if state.get("service_ok"):
        payload["next"] = "已就绪：先跑 agent list / rooms --refresh 做只读冒烟测试（不要裸跑 room list，它会内联全部消息）。"
    elif launch_error:
        payload["hint"] = f"启动桌面版失败：{launch_error}；请手动启动或指定 CSGCLAW_APP。"
    elif app and args.no_launch:
        payload["hint"] = f"检测到桌面版 {app}，但使用了 --no-launch；请手动启动后重试。"
    elif app:
        payload["hint"] = "已尝试启动桌面版但服务仍不可达：确认已登录、界面已打开，或检查 endpoint/token。"
    else:
        payload["hint"] = "未找到桌面版：请安装/启动 CSGClaw，或设置 CSGCLAW_BASE_URL/CSGCLAW_ACCESS_TOKEN 连接远程服务。"
    print_json(payload)
    return 0 if state.get("service_ok") else 1


def cmd_state(args: argparse.Namespace) -> int:
    state = read_state(args.endpoint, args.token)
    if not state:
        print_json({"ok": False, "hint": "尚未初始化：运行 scripts/csgclaw_cli.py init", "state_path": str(state_path(args.endpoint, args.token))})
        return 1
    age = state_age_seconds(state)
    payload = {"ok": True, "cached": True, "age_seconds": round(age, 1) if age is not None else None, "ttl_seconds": ttl_seconds(), **state}
    print_json(payload)
    return 0


def cmd_doctor(args: argparse.Namespace) -> int:
    state, cached = ensure_state(args.refresh, args.endpoint, args.token, from_arg=bool(args.endpoint))
    payload = {"ok": bool(state.get("service_ok")), "cached": cached, **state}
    print_json(payload)
    return 0 if state.get("service_ok") else 1


# --------------------------------------------------------------------------
# Resolve
# --------------------------------------------------------------------------
def match_score(item: dict[str, Any], query: str) -> tuple[int, str]:
    q = query.strip().lower()
    if not q:
        return (1, "")
    fields = ["id", "name", "title", "display_name", "nickname", "description", "agent_name"]
    best = (0, "")
    for field in fields:
        raw = item.get(field)
        if not isinstance(raw, str) or not raw.strip():
            continue
        value = raw.strip().lower()
        if value == q:
            score = 1000
        elif value.startswith(q):
            score = 500
        elif q in value:
            score = 200
        else:
            continue
        if score > best[0]:
            best = (score, field)
    return best


def cmd_resolve(args: argparse.Namespace) -> int:
    if args.kind == "room":
        items, meta = load_room_index(args.endpoint, args.token)
        if args.refresh or not meta:
            items, _fetched_at, error = refresh_room_index(args.endpoint, args.token, 180)
            if error:
                print_json({"ok": False, "kind": "room", "error": error})
                return 1
    else:
        proc = run_cli(LIST_ARGS[args.kind], endpoint=args.endpoint, token=args.token, timeout=60)
        if proc.returncode != 0:
            print_json({"ok": False, "kind": args.kind, "error": (proc.stderr or proc.stdout).strip()})
            return 1
        try:
            items = normalize_items(parse_json(proc.stdout))
        except json.JSONDecodeError:
            print_json({"ok": False, "kind": args.kind, "error": "返回了非 JSON 结果"})
            return 1

    scored = []
    for item in items:
        score, field = match_score(item, args.query)
        if args.query and score == 0:
            continue
        scored.append((score, field, item))
    scored.sort(key=lambda row: (-row[0], str(row[2].get("id", ""))))

    keep_fields = (
        "title", "description", "type", "channel", "is_direct", "members", "member_names",
        "agent_id", "user_id", "participant_id", "lead_agent_id", "member_agent_ids",
        "runtime_kind", "role", "version",
    )
    matches = []
    for score, field, item in scored[: args.limit]:
        entry = {
            "id": item.get("id"),
            "name": item.get("name") or item.get("title") or item.get("display_name") or item.get("nickname"),
            "status": agent_state(item),
            "matched_field": field or None,
            "score": score,
        }
        for key in keep_fields:
            if key in item and item[key] not in (None, "", [], {}):
                value = item[key]
                if isinstance(value, str) and len(value) > 240:
                    value = value[:240] + "…"
                entry[key] = value
        matches.append(entry)
    print_json({"ok": bool(matches), "kind": args.kind, "query": args.query, "count": len(matches), "matches": matches})
    return 0 if matches else 1


# --------------------------------------------------------------------------
# Wait / preflight
# --------------------------------------------------------------------------
def cmd_wait_agent(args: argparse.Namespace) -> int:
    started = time.monotonic()
    deadline = started + args.timeout
    attempts = 0
    last: dict[str, Any] = {}
    while True:
        attempts += 1
        proc = run_cli(["agent", "get", "--id", args.id], endpoint=args.endpoint, token=args.token, timeout=30)
        if proc.returncode != 0:
            last = {"ok": False, "agent_id": args.id, "attempt": attempts, "error": (proc.stderr or proc.stdout).strip()}
        else:
            try:
                items = normalize_items(parse_json(proc.stdout))
            except json.JSONDecodeError:
                items = []
            item = items[0] if items else {}
            state = agent_state(item)
            contains_ok = not args.contains or args.contains in json.dumps(item, ensure_ascii=False)
            last = {
                "ok": False,
                "agent_id": args.id,
                "attempt": attempts,
                "state": state,
                "contains_expected": contains_ok,
                "elapsed_seconds": round(time.monotonic() - started, 1),
            }
            if state == "running" and contains_ok:
                last.update(ok=True, message="智能体已 running，配置检查通过")
                print_json(last)
                return 0
        if time.monotonic() >= deadline:
            last["message"] = "等待超时：未达到 running/期望配置。请核对 agent get 返回的状态，不要无限重试或连续重复修改。"
            print_json(last)
            return 1
        time.sleep(args.interval)


def cmd_preflight_agent(args: argparse.Namespace) -> int:
    agent_ids: list[str] = list(args.id or [])
    team_info: dict[str, Any] | None = None
    team_ok = True

    if args.team:
        proc = run_cli(["team", "get", "--id", args.team], endpoint=args.endpoint, token=args.token, timeout=30)
        if proc.returncode != 0:
            print_json({"ok": False, "team_id": args.team, "error": (proc.stderr or proc.stdout).strip()})
            return 1
        try:
            teams = normalize_items(parse_json(proc.stdout))
        except json.JSONDecodeError:
            teams = []
        team = teams[0] if teams else {}
        if not team:
            print_json({"ok": False, "team_id": args.team, "error": "team not found"})
            return 1
        team_info = {
            "id": team.get("id"),
            "title": team.get("title"),
            "status": team.get("status"),
            "lead_agent_id": team.get("lead_agent_id"),
            "member_agent_ids": team.get("member_agent_ids") or [],
        }
        team_ok = team_info.get("status") in (None, "", "active")
        for aid in [team_info.get("lead_agent_id")] + list(team_info["member_agent_ids"]):
            if aid and aid not in agent_ids:
                agent_ids.append(aid)

    seen: set[str] = set()
    ordered_ids: list[str] = []
    for aid in agent_ids:
        if aid and aid not in seen:
            seen.add(aid)
            ordered_ids.append(aid)
    if not ordered_ids:
        print_json({"ok": False, "error": "请用 --id 指定 agent，或用 --team 指定团队"})
        return 1

    results: list[dict[str, Any]] = []
    for aid in ordered_ids:
        proc = run_cli(["agent", "get", "--id", aid], endpoint=args.endpoint, token=args.token, timeout=30)
        if proc.returncode != 0:
            results.append({"id": aid, "ready": False, "blocking_issues": ["agent 不存在或无法读取"], "error": (proc.stderr or proc.stdout).strip()})
            continue
        try:
            items = normalize_items(parse_json(proc.stdout))
        except json.JSONDecodeError:
            items = []
        item = items[0] if items else {}
        if not item:
            results.append({"id": aid, "ready": False, "blocking_issues": ["agent 不存在或无法读取"]})
            continue

        state = agent_state(item)
        runtime = item.get("runtime") if isinstance(item.get("runtime"), dict) else {}
        runtime_name = item.get("runtime_name") or runtime.get("name") or ""
        model_config = item.get("model_config") if isinstance(item.get("model_config"), dict) else {}
        model_id = model_config.get("model_id") or ""
        provider_id = model_config.get("model_provider_id") or ""

        log_lines: list[str] = []
        logs_checked = False
        if os.environ.get("CSGCLAW_CALLER_AGENT_ID") not in {"agent-manager", "u-manager", "manager"}:
            log_proc = run_cli(["agent", "logs", aid, "-n", str(args.logs)], endpoint=args.endpoint, token=args.token, timeout=30)
            if log_proc.returncode == 0:
                logs_checked = True
                try:
                    log_data = parse_json(log_proc.stdout)
                    log_text = log_data.get("logs", "") if isinstance(log_data, dict) else ""
                except json.JSONDecodeError:
                    log_text = log_proc.stdout or ""
                for line in str(log_text).splitlines():
                    if re.search(r"level=(ERROR|FATAL)|panic", line, re.IGNORECASE):
                        log_lines.append(line.strip()[:300])
        critical_logs = [
            line for line in log_lines
            if re.search(r"(model|provider).*(not found|unavailable|invalid|unknown|failed)|panic|fatal", line, re.IGNORECASE)
        ]

        checks = {
            "exists": True,
            "running": state == "running",
            "runtime_name": bool(runtime_name),
            "model_id": bool(model_id),
            "model_provider_id": bool(provider_id),
            "logs_checked": logs_checked,
            "fatal_or_model_log_error": not critical_logs if logs_checked else None,
        }
        issues: list[str] = []
        if not checks["running"]:
            issues.append(f"runtime.state={state}，需要启动并等待 running")
        if not checks["runtime_name"]:
            issues.append("runtime 名称为空")
        if not checks["model_id"]:
            issues.append("model_config.model_id 为空")
        if not checks["model_provider_id"]:
            issues.append("model_config.model_provider_id 为空")
        if critical_logs:
            issues.append("日志出现 fatal/panic 或模型/Provider 不可用错误")
        if not team_ok and team_info is not None:
            issues.append(f"team status={team_info.get('status')}，不是 active")

        results.append({
            "id": item.get("id") or aid,
            "name": item.get("name") or "",
            "role": item.get("role") or "",
            "state": state,
            "runtime": runtime_name,
            "model_id": model_id,
            "model_provider_id": provider_id,
            "ready": not issues,
            "checks": checks,
            "blocking_issues": issues,
            "recent_log_error_lines": len(log_lines),
            "critical_log_lines": critical_logs[:3],
        })

    ok = team_ok and all(row.get("ready") for row in results)
    print_json({
        "ok": ok,
        "team": team_info,
        "checked": len(results),
        "agents": results,
        "next_action": "可以创建任务" if ok else "不要创建任务：先按 blocking_issues 修复未启动/模型/provider/日志问题，再重新 preflight",
    })
    return 0 if ok else 1


def compact_task(item: dict[str, Any]) -> dict[str, Any]:
    """Keep monitor output small enough to be useful in an agent turn."""
    keys = (
        "id", "title", "status", "assignment_type", "assignment_id", "team_id", "room_id",
        "assigned_to", "assigned_to_agent_name", "claimed_by", "claimed_by_agent_name",
        "attempt", "priority", "created_at", "updated_at", "completed_at", "room_title",
    )
    out: dict[str, Any] = {}
    for key in keys:
        value = item.get(key)
        if value not in (None, "", [], {}):
            out[key] = value
    for key in ("error", "reason", "last_error", "result"):
        value = item.get(key)
        if isinstance(value, str) and value.strip():
            out[key] = value.strip()[:1200]
    return out


def classify_task(status: str, text: str) -> dict[str, Any]:
    """Classify a task state and error text into an operator action."""
    low = text.lower()
    terminal = status in {"completed", "failed", "blocked", "cancelled"}
    if status == "unreachable" and re.search(r"task.*not found|unknown task|no such task|任务.*不存在", low):
        return {"kind": "task_not_found", "transient": False, "terminal": False,
                "action": "fix_task_id", "reason": "任务 ID 不存在或不可见，检查 task list/get"}
    if status == "completed":
        return {"kind": "completed", "transient": False, "terminal": True,
                "action": "deliver_result", "reason": "任务已完成，核对交付物并向用户汇报"}
    if status == "cancelled":
        return {"kind": "cancelled", "transient": False, "terminal": True,
                "action": "report_cancelled", "reason": "任务已取消，确认取消原因后告知用户"}
    if re.search(r"\b429\b|too many requests|rate[ -]?limit|quota|限流", low):
        return {"kind": "rate_limited", "transient": True, "terminal": terminal,
                "action": "retry_with_backoff", "reason": "模型/服务端限流，属于可重试错误"}
    if re.search(r"\b5\d{2}\b|bad gateway|service unavailable|gateway timeout|internal server error|兼容|compatib", low):
        return {"kind": "provider_5xx", "transient": True, "terminal": terminal,
                "action": "retry_with_backoff", "reason": "模型服务或上游兼容性错误，先退避重试"}
    if re.search(r"timeout|timed out|deadline exceeded|context canceled|超时", low):
        return {"kind": "timeout", "transient": True, "terminal": terminal,
                "action": "retry_with_backoff", "reason": "调用超时，先确认原任务状态，避免重复执行"}
    if status == "unreachable" and re.search(r"connection (reset|refused|aborted)|unexpected eof|network is unreachable|temporary failure", low):
        return {"kind": "network_error", "transient": True, "terminal": False,
                "action": "retry_with_backoff", "reason": "连接暂时中断，退避重试"}
    if status == "unreachable":
        return {"kind": "cli_unreachable", "transient": False, "terminal": False,
                "action": "fix_cli_or_endpoint", "reason": "无法读取任务，先检查 CLI、连接和服务"}
    if re.search(r"model.*(not found|invalid|unavailable|unknown)|provider.*(not found|invalid|unavailable|unknown)|模型.*(不存在|不可用|无效)", low):
        return {"kind": "model_config", "transient": False, "terminal": terminal,
                "action": "fix_model_or_provider", "reason": "模型或 provider 配置错误，重试无效"}
    if re.search(r"agent.*(not running|stopped)|智能体.*(未启动|停止)|runtime.*(not running|stopped)", low):
        return {"kind": "agent_not_running", "transient": False, "terminal": terminal,
                "action": "start_agent_then_retry", "reason": "执行者未运行，先启动并 preflight"}
    if status == "blocked":
        return {"kind": "task_blocked", "transient": False, "terminal": True,
                "action": "inspect_and_ask_or_fix", "reason": "任务被阻塞，需判断缺输入、权限还是执行者问题"}
    if status == "failed":
        return {"kind": "task_failed", "transient": False, "terminal": True,
                "action": "inspect_and_decide", "reason": "任务失败，先查原因；可在安全前提下重试或换人"}
    if status in {"assigned", "pending", "claimed", "dispatched", "submitted", "planned", "in_progress", "working"}:
        return {"kind": "working", "transient": False, "terminal": False,
                "action": "continue_monitoring", "reason": "任务仍在执行，继续等待"}
    return {"kind": "unknown", "transient": False, "terminal": terminal,
            "action": "inspect_task", "reason": "状态或错误无法自动分类，先 task get/events 检查"}


def cmd_monitor_task(args: argparse.Namespace) -> int:
    started = time.monotonic()
    deadline = started + max(1, args.timeout)
    interval = max(1.0, args.interval)
    max_interval = max(interval, args.max_interval)
    attempts = 0
    poll_failures = 0
    last_status = ""
    unchanged = 0
    events: list[dict[str, Any]] = []

    status = "unreachable"
    item: dict[str, Any] = {}
    cli = find_cli(endpoint=args.endpoint, token=args.token)
    while (remaining := deadline - time.monotonic()) > 0:
        attempts += 1
        item = {}
        error = ""
        try:
            proc = run_cli(["task", "get", "--task", args.task], endpoint=args.endpoint,
                           token=args.token, cli=cli, timeout=min(45, remaining), raise_timeout=True)
            if proc.returncode != 0:
                error = (proc.stderr or proc.stdout).strip()
            else:
                values = normalize_items(parse_json(proc.stdout))
                item = values[0] if values else {}
        except subprocess.TimeoutExpired:
            error = "task get timeout"
        except json.JSONDecodeError:
            error = "task get 返回了非 JSON"
        status = str(item.get("status") or "unreachable")
        text = "\n".join(str(item.get(key) or "") for key in ("error", "reason", "last_error")) + "\n" + error
        classification = classify_task(status, text)
        poll_failures = poll_failures + 1 if status == "unreachable" and classification["transient"] else 0
        if poll_failures >= 4:
            classification.update(action="continue_monitoring", reason="连续四次读取失败，任务状态未知，请稍后恢复监控")
        changed = status != last_status
        if not changed:
            unchanged += 1
        else:
            unchanged = 0
            last_status = status
        event: dict[str, Any] = {
            "attempt": attempts,
            "at": datetime.now(timezone.utc).isoformat(timespec="seconds"),
            "status": status,
            "elapsed_seconds": round(time.monotonic() - started, 1),
            "classification": classification,
            "unchanged_checks": unchanged,
            **({"task": compact_task(item)} if item and (changed or attempts == 1) else {}),
            **({"error": error[:800]} if error else {}),
        }
        if status != "unreachable" and unchanged >= max(1, args.stale_after) and not classification["terminal"]:
            event["warning"] = "stalled"
            event["next_action"] = "检查 agent get 和任务事件；必要时退避后重试或切换执行者"
        events.append(event)
        stop_polling = status == "unreachable" and (not classification["transient"] or poll_failures >= 4)
        if classification["terminal"] or stop_polling:
            break
        remaining = deadline - time.monotonic()
        if remaining > 0:
            time.sleep(min(interval, remaining))
        interval = min(max_interval, interval * 1.5)
    else:
        classification = {"kind": "monitoring_timeout", "transient": True, "terminal": False,
                          "action": "continue_monitoring", "reason": "监控超时，未确认任务结束；不要重复派单"}

    print_json({
        "ok": status == "completed",
        "task_id": args.task,
        "terminal": classification["terminal"],
        "status": status,
        "attempts": attempts,
        "elapsed_seconds": round(time.monotonic() - started, 1),
        "classification": classification,
        "task": compact_task(item),
        "events": events,
    })
    return 0 if status == "completed" else 1


def task_stage(item: dict[str, Any]) -> str:
    status = str(item.get("status") or "").lower()
    if status in {"completed"}:
        return "已完成"
    if status in {"failed"}:
        return "失败"
    if status in {"cancelled", "canceled"}:
        return "已取消"
    if status in {"blocked"}:
        return "阻塞"
    if status in {"review", "reviewing", "pending_review"}:
        return "待验收"
    if status in {"in_progress", "working", "claimed"}:
        return "进行中"
    if status in {"dispatched", "assigned"}:
        return "已派发"
    if status in {"planned"}:
        return "待派发"
    if status in {"submitted", "pending", "created", ""}:
        return "待规划"
    return status or "未知"


def cmd_verify_task(args: argparse.Namespace) -> int:
    """Assert the task and its room are visible in the records the GUI reads."""
    proc = run_cli(["task", "get", "--task", args.task], endpoint=args.endpoint, token=args.token, timeout=45)
    if proc.returncode != 0:
        print_json({
            "ok": False,
            "task_id": args.task,
            "blocking_issues": ["task get 失败，任务不存在或不可见"],
            "error": (proc.stderr or proc.stdout).strip()[:1000],
        })
        return 1
    try:
        task_items = normalize_items(parse_json(proc.stdout))
    except json.JSONDecodeError:
        print_json({"ok": False, "task_id": args.task, "blocking_issues": ["task get 返回非 JSON"]})
        return 1
    task = task_items[0] if task_items else {}
    if not task:
        print_json({"ok": False, "task_id": args.task, "blocking_issues": ["task get 返回空任务"]})
        return 1

    issues: list[str] = []
    warnings: list[str] = []
    checks: dict[str, Any] = {}
    assignment = str(task.get("assignment_type") or "")
    room_id = str(task.get("room_id") or "")

    checks["task_readable"] = True
    if args.expect_assignment and assignment != args.expect_assignment:
        issues.append(f"assignment_type={assignment or '空'}，期望 {args.expect_assignment}")
    checks["assignment_type"] = assignment
    checks["expected_assignment"] = args.expect_assignment or ""

    list_proc = run_cli(["task", "list"], endpoint=args.endpoint, token=args.token, timeout=45)
    global_tasks: list[dict[str, Any]] = []
    if list_proc.returncode == 0:
        try:
            global_tasks = normalize_items(parse_json(list_proc.stdout))
        except json.JSONDecodeError:
            warnings.append("task list 返回非 JSON，无法断言全局任务列表可见")
    else:
        warnings.append("task list 失败，无法断言全局任务列表可见")
    checks["task_in_global_list"] = any(str(item.get("id") or "") == args.task for item in global_tasks)
    if not checks["task_in_global_list"]:
        issues.append("任务不在 task list 中，GUI 任务列表可能不可见")

    checks["has_room_id"] = bool(room_id)
    if not room_id:
        issues.append("task.room_id 为空，无法定位可见房间")

    room: dict[str, Any] | None = None
    if room_id:
        rooms, _meta = load_room_index(args.endpoint, args.token)
        room = next((item for item in rooms if str(item.get("id") or "") == room_id), None)
        # The cache may predate a just-created room; refresh once on a miss or when forced.
        if room is None or args.refresh_rooms:
            rooms, _fetched_at, error = refresh_room_index(args.endpoint, args.token, 180)
            if error:
                warnings.append(error + "；无法断言房间可见")
            room = next((item for item in rooms if str(item.get("id") or "") == room_id), None)
        checks["room_found"] = room is not None
        if room is None:
            issues.append(f"room {room_id} 不在 room list 中，协作空间可能不可见")
        else:
            checks["room_type"] = room.get("type")
            checks["room_task_session"] = room.get("task_session")
            checks["room_source_team_id"] = room.get("source_team_id")
            checks["room_is_direct"] = room.get("is_direct")
            if assignment == "room" or args.expect_assignment == "room":
                if room.get("type") != "on_demand":
                    issues.append(f"房间 type={room.get('type')}，房间任务要求 on_demand")
                if room.get("is_direct") is True:
                    issues.append("房间是私聊（is_direct=true），不是协作空间")
                # task_session 只对私聊任务会话和 --team 房间有意义；普通 on_demand 协作房间
                # 由 --member-ids 创建时它就是 false，不影响房间任务可见性（实测 task-130）。
                if args.team and room.get("task_session") is not True:
                    issues.append("团队房间 task_session 不为 true：房间可能不是用 room create --team 创建的")
                elif not args.team:
                    checks["room_task_session_note"] = "task_session 仅对私聊任务会话与团队房间有意义，非团队 on_demand 房间可为 false"
            if args.team:
                if str(room.get("source_team_id") or "") != args.team:
                    issues.append(f"room.source_team_id={room.get('source_team_id') or '空'}，期望 {args.team}")

    team_info: dict[str, Any] | None = None
    if args.team:
        team_proc = run_cli(["team", "get", "--id", args.team], endpoint=args.endpoint, token=args.token, timeout=30)
        if team_proc.returncode != 0:
            issues.append(f"team get 失败，无法校验团队成员：{(team_proc.stderr or team_proc.stdout).strip()[:300]}")
        else:
            try:
                team_items = normalize_items(parse_json(team_proc.stdout))
            except json.JSONDecodeError:
                team_items = []
            team_info = team_items[0] if team_items else None
            if not team_info:
                issues.append("team get 返回空团队")
            elif room is not None:
                member_agent_ids = [team_info.get("lead_agent_id")] + list(team_info.get("member_agent_ids") or [])
                member_agent_ids = [item for item in member_agent_ids if item]
                participant_proc = run_cli(["participant", "list"], endpoint=args.endpoint, token=args.token, timeout=45)
                participants: list[dict[str, Any]] = []
                if participant_proc.returncode == 0:
                    try:
                        participants = normalize_items(parse_json(participant_proc.stdout))
                    except json.JSONDecodeError:
                        warnings.append("participant list 返回非 JSON，无法校验团队成员")
                # room list 的 members 是 user_id（如 user-news-briefing），
                # 而 room create --member-ids 接收 participant ID。这里映射 agent_id -> user_id。
                agent_to_user = {
                    str(item.get("agent_id") or ""): str(item.get("user_id") or "")
                    for item in participants
                    if item.get("agent_id") and item.get("user_id")
                }
                expected_members: list[str] = []
                missing_mapping: list[str] = []
                for aid in member_agent_ids:
                    uid = agent_to_user.get(aid)
                    if uid:
                        expected_members.append(uid)
                    else:
                        missing_mapping.append(aid)
                room_members = {str(item) for item in (room.get("members") or [])}
                missing_in_room = [uid for uid in expected_members if uid not in room_members]
                checks["team_member_user_ids"] = expected_members
                checks["team_members_missing_in_room"] = missing_in_room
                checks["team_agents_without_user_mapping"] = missing_mapping
                if missing_mapping:
                    issues.append(f"团队成员缺少 user_id 映射：{', '.join(missing_mapping)}")
                if missing_in_room:
                    issues.append(f"团队成员不在房间（user_id）：{', '.join(missing_in_room)}")

    if assignment == "team":
        warnings.append("Team Task 是 legacy：通常生成 free 执行房间，GUI 可能无入口；新协作请用团队房间 + 房间任务")
    if not task.get("assigned_to"):
        warnings.append("任务还没有 assigned_to（可能在待规划/待派发阶段）")
    for key in ("title", "status", "created_at", "updated_at"):
        if not task.get(key):
            warnings.append(f"任务卡片字段 {key} 为空")
    deliverable_text = task.get("result") or task.get("report")
    if str(task.get("status") or "") == "completed" and not deliverable_text:
        warnings.append("任务已完成但 result/report 为空，交付物入口可能缺失")

    task_card = {
        "id": task.get("id"),
        "title": task.get("title"),
        "assignment_type": assignment,
        "room_id": room_id,
        "assigned_to": task.get("assigned_to"),
        "assigned_to_agent_name": task.get("assigned_to_agent_name"),
        "status": task.get("status"),
        "current_stage": task_stage(task),
        "created_at": task.get("created_at"),
        "updated_at": task.get("updated_at"),
        "result": task.get("result") or task.get("report"),
        "report_status": task.get("report_status"),
    }
    ok = not issues
    print_json({
        "ok": ok,
        "task_id": args.task,
        "checks": checks,
        "blocking_issues": issues,
        "warnings": warnings,
        "task_card": task_card,
        "room": {key: room.get(key) for key in ("id", "title", "type", "task_session", "source_team_id", "is_direct", "members", "member_names")} if room else None,
        "team": {
            "id": team_info.get("id"),
            "title": team_info.get("title"),
            "lead_agent_id": team_info.get("lead_agent_id"),
            "member_agent_ids": team_info.get("member_agent_ids"),
        } if team_info else None,
        "gui_check": "CLI 只能证明任务/房间记录可见；最终以 GUI 截图或用户目视为准。若 CLI 通过但 GUI 看不到，报告可见性缺陷，不要重复建任务。",
    })
    return 0 if ok else 1


# --------------------------------------------------------------------------
# Room index + incremental chat polling
# --------------------------------------------------------------------------
ZERO_WIDTH = "\u200b\u200c\u200d\ufeff"
ZERO_WIDTH_RE = re.compile("[" + ZERO_WIDTH + "]")
FAILED_TURN_STATUS = {"failed", "canceled", "cancelled", "error"}
TERMINAL_TURN_STATUS = FAILED_TURN_STATUS | {"succeeded", "completed"}


def clean_text(value: Any) -> str:
    if value is None:
        return ""
    return ZERO_WIDTH_RE.sub("", str(value)).strip()


def rooms_index_path(endpoint: str | None = None, token: str | None = None) -> Path:
    return cache_path("rooms-index", endpoint, token)


def summarize_room(room: dict[str, Any]) -> dict[str, Any]:
    messages = room.get("messages")
    messages = messages if isinstance(messages, list) else []
    last_at = ""
    for item in reversed(messages):
        if isinstance(item, dict) and item.get("created_at"):
            last_at = str(item.get("created_at"))
            break
    return {
        "id": room.get("id"),
        "title": room.get("title") or "",
        "type": room.get("type") or "",
        "is_direct": bool(room.get("is_direct")),
        "task_session": bool(room.get("task_session")),
        "source_team_id": room.get("source_team_id") or "",
        "member_names": room.get("member_names") or [],
        "members": room.get("members") or [],
        "description": room.get("description") or "",
        "created_by": room.get("created_by") or "",
        "created_at": room.get("created_at") or "",
        "message_count": len(messages),
        "last_message_at": last_at,
    }


def load_room_index(endpoint: str | None = None, token: str | None = None) -> tuple[list[dict[str, Any]], dict[str, Any]]:
    path = rooms_index_path(endpoint, token)
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError):
        return [], {}
    items = data.get("rooms") if isinstance(data, dict) else None
    if not isinstance(items, list) or not all(isinstance(item, dict) for item in items):
        return [], {}
    return items, data


def refresh_room_index(
    endpoint: str | None = None,
    token: str | None = None,
    timeout: int = 180,
) -> tuple[list[dict[str, Any]], str, str]:
    proc = run_cli(["room", "list"], endpoint=endpoint, token=token, timeout=max(60, timeout))
    raw_text = (proc.stdout or "").strip()
    if proc.returncode != 0 or not raw_text:
        return [], "", f"room list 失败或输出为空（exit={proc.returncode}）：{(proc.stderr or '')[:500]}"
    try:
        raw = parse_json(raw_text)
    except json.JSONDecodeError as exc:
        return [], "", f"room list 返回非法 JSON（可能被截断）：{exc}"
    rooms = normalize_items(raw)
    summaries = [summarize_room(item) for item in rooms]
    fetched_at = datetime.now(timezone.utc).isoformat(timespec="seconds")
    try:
        write_private_json(rooms_index_path(endpoint, token), {"fetched_at": fetched_at, "rooms": summaries})
    except OSError as exc:
        return summaries, fetched_at, f"写入房间缓存失败：{exc}"
    return summaries, fetched_at, ""


def cmd_rooms(args: argparse.Namespace) -> int:
    if args.refresh:
        summaries, fetched_at, error = refresh_room_index(args.endpoint, args.token, args.timeout)
        if error:
            die(error, 3)
    else:
        summaries, meta = load_room_index(args.endpoint, args.token)
        fetched_at = str(meta.get("fetched_at") or "")
        if not meta:
            die("没有房间缓存；先运行：csgclaw_cli.py rooms --refresh", 2)

    items = summaries
    if args.id:
        wanted = {part.strip() for part in args.id.split(",") if part.strip()}
        items = [item for item in items if str(item.get("id")) in wanted]
    if args.direct in {"true", "false"}:
        expected = args.direct == "true"
        items = [item for item in items if bool(item.get("is_direct")) is expected]
    if args.type:
        items = [item for item in items if str(item.get("type")) == args.type]
    if args.query:
        needle = args.query.casefold()
        def matches(item: dict[str, Any]) -> bool:
            haystack = " ".join([
                str(item.get("id") or ""),
                str(item.get("title") or ""),
                str(item.get("description") or ""),
                " ".join(str(x) for x in (item.get("member_names") or [])),
                " ".join(str(x) for x in (item.get("members") or [])),
            ]).casefold()
            return needle in haystack
        items = [item for item in items if matches(item)]

    items = sorted(items, key=lambda item: str(item.get("last_message_at") or ""), reverse=True)
    total = len(items)
    limit = max(0, args.limit)
    if limit:
        items = items[:limit]
    print_json({
        "ok": True,
        "fetched_at": fetched_at,
        "cache": str(rooms_index_path(args.endpoint, args.token)),
        "total": total,
        "returned": len(items),
        "rooms": items,
    })
    return 0


def message_final(message: dict[str, Any]) -> bool:
    msg_id = str(message.get("id") or "")
    if msg_id.endswith("-final"):
        return True
    metadata = message.get("metadata")
    if isinstance(metadata, dict):
        csg = metadata.get("csgclaw")
        if isinstance(csg, dict):
            if str(csg.get("delivery_kind") or "") == "final":
                return True
            progress = csg.get("turn_progress")
            if isinstance(progress, dict) and str(progress.get("status") or "") in TERMINAL_TURN_STATUS:
                return True
        if str(metadata.get("delivery_kind") or "") == "final":
            return True
    return False


def message_status(message: dict[str, Any]) -> str:
    metadata = message.get("metadata")
    if isinstance(metadata, dict):
        csg = metadata.get("csgclaw")
        if isinstance(csg, dict):
            progress = csg.get("turn_progress")
            if isinstance(progress, dict) and progress.get("status") in TERMINAL_TURN_STATUS:
                return str(progress["status"])
            if csg.get("delivery_kind"):
                return str(csg.get("delivery_kind"))
            if isinstance(progress, dict) and progress.get("status"):
                return str(progress.get("status"))
    return "progress"


def room_sender_names(room_id: str, endpoint: str | None, token: str | None) -> dict[str, str]:
    items, _ = load_room_index(endpoint, token)
    for room in items:
        if str(room.get("id")) != room_id:
            continue
        members = room.get("members") or []
        names = room.get("member_names") or []
        return {str(member): str(name) for member, name in zip(members, names)}
    return {}


def cmd_chat(args: argparse.Namespace) -> int:
    started = time.monotonic()
    deadline = started + max(5, args.timeout)
    interval = max(1.0, args.interval)
    content = args.message or ""
    if args.message_file:
        try:
            content = Path(args.message_file).expanduser().read_text(encoding="utf-8")
        except OSError as exc:
            die(f"读取 --message-file 失败：{exc}", 2)
    if content and not args.sender_id:
        die("发送消息必须提供 --sender-id", 2)

    def fetch_messages() -> tuple[list[dict[str, Any]], str]:
        remaining = max(5, int(deadline - time.monotonic()))
        proc = run_cli(["message", "list", "--room-id", args.room], endpoint=args.endpoint,
                       token=args.token, timeout=min(90, remaining))
        text = (proc.stdout or "").strip()
        if proc.returncode != 0 or not text:
            return [], (proc.stderr or "message list 返回空输出")[:500]
        try:
            return normalize_items(parse_json(text)), ""
        except json.JSONDecodeError as exc:
            return [], f"message list 返回非法 JSON：{exc}"

    # Baseline before sending, so a fast reply cannot be missed.
    baseline, error = fetch_messages()
    if error:
        die(error, 3)

    def snapshot(message: dict[str, Any]) -> tuple[str, bool, str]:
        return clean_text(message.get("content")), message_final(message), message_status(message)

    seen: dict[str, tuple[str, bool, str]] = {}
    for message in baseline:
        msg_id = str(message.get("id") or "")
        seen[msg_id] = snapshot(message)
        if args.after_id and msg_id == args.after_id:
            break
    printed_final: set[str] = set()
    printed_progress: set[str] = set()
    names = room_sender_names(args.room, args.endpoint, args.token)

    sent: dict[str, Any] = {}
    if content:
        cmd = ["message", "create", "--channel", "csgclaw", "--room-id", args.room,
               "--sender-id", args.sender_id, "--content", content]
        if args.client_message_id:
            cmd += ["--client-message-id", args.client_message_id]
        proc = run_cli(cmd, endpoint=args.endpoint, token=args.token, timeout=60)
        if proc.returncode != 0:
            die(f"发送消息失败：{(proc.stderr or proc.stdout or '').strip()[:500]}", 3)
        try:
            sent = parse_json(proc.stdout) or {}
        except json.JSONDecodeError:
            sent = {}
        if isinstance(sent, list):
            sent = sent[0] if sent and isinstance(sent[0], dict) else {}
        if not isinstance(sent, dict):
            sent = {}
        # Do not echo our own message back as a progress line on the next poll.
        sent_id = str(sent.get("id") or sent.get("message_id") or "")
        if sent_id:
            seen.setdefault(sent_id, (content, False, "progress"))
            printed_progress.add(sent_id)

    polls = 0
    while True:
        polls += 1
        messages, error = fetch_messages()
        if error:
            if time.monotonic() >= deadline:
                print_json({"ok": False, "timed_out": True, "room_id": args.room,
                            "polls": polls, "error": error})
                return 1
            time.sleep(interval)
            continue

        final_message: dict[str, Any] | None = None
        for message in messages:
            msg_id = str(message.get("id") or "")
            if not msg_id:
                continue
            current = snapshot(message)
            if current == seen.get(msg_id):
                continue
            seen[msg_id] = current
            text, final, status = current
            if final:
                if not text and status not in FAILED_TURN_STATUS:
                    continue
                if msg_id not in printed_final:
                    printed_final.add(msg_id)
                    final_message = message
                    if args.json:
                        print(json.dumps({"type": "final", "id": msg_id, "status": status,
                                          "sender_id": message.get("sender_id"),
                                          "sender_name": names.get(str(message.get("sender_id")), ""),
                                          "content": text}, ensure_ascii=False))
                    elif text:
                        print(text, flush=True)
            elif text:
                if msg_id not in printed_progress:
                    printed_progress.add(msg_id)
                    if args.json:
                        print(json.dumps({"type": "progress", "id": msg_id,
                                          "status": message_status(message),
                                          "sender_id": message.get("sender_id"),
                                          "sender_name": names.get(str(message.get("sender_id")), ""),
                                          "content": text}, ensure_ascii=False))
                    else:
                        who = names.get(str(message.get("sender_id")), str(message.get("sender_id") or ""))
                        print(f"[{who or msg_id}] {text}", flush=True)
        if final_message is not None:
            final_status = message_status(final_message)
            result = {
                "ok": final_status not in FAILED_TURN_STATUS,
                "timed_out": False,
                "room_id": args.room,
                "polls": polls,
                "elapsed_seconds": round(time.monotonic() - started, 1),
                "sent": {k: sent.get(k) for k in ("id", "message_id") if sent.get(k)},
                "final": {
                    "id": final_message.get("id"),
                    "sender_id": final_message.get("sender_id"),
                    "sender_name": names.get(str(final_message.get("sender_id")), ""),
                    "status": final_status,
                    "content": clean_text(final_message.get("content")),
                },
            }
            print_json(result)
            return 0 if result["ok"] else 1
        if time.monotonic() >= deadline:
            print_json({
                "ok": False,
                "timed_out": True,
                "room_id": args.room,
                "polls": polls,
                "elapsed_seconds": round(time.monotonic() - started, 1),
                "last_messages": [
                    {"id": m.get("id"), "sender_id": m.get("sender_id"),
                     "status": message_status(m), "content": clean_text(m.get("content"))[:300]}
                    for m in messages[-5:]
                ],
            })
            return 1
        time.sleep(interval)


def cmd_run(args: argparse.Namespace) -> int:
    command_args = list(args.args)
    if command_args and command_args[0] == "--":
        command_args = command_args[1:]
    if not command_args:
        die("run 需要在 -- 之后提供 csgclaw-cli 参数，例如：run -- agent list")
    proc = run_cli(
        command_args,
        output="table" if args.table else "json",
        endpoint=args.endpoint,
        token=args.token,
        timeout=args.timeout,
    )
    if proc.stdout:
        print(proc.stdout, end="")
    if proc.stderr:
        print(proc.stderr, end="", file=sys.stderr)
    return proc.returncode


def main() -> int:
    parser = argparse.ArgumentParser(description="CSGClaw CLI helper (portable, cached)")
    sub = parser.add_subparsers(dest="command", required=True)

    p_bootstrap = sub.add_parser("bootstrap", help="locate/launch CSGClaw, wait for service, then init")
    p_bootstrap.add_argument("--no-launch", action="store_true", help="probe only; never open the desktop app")
    p_bootstrap.add_argument("--wait", type=float, default=90.0, help="seconds to wait for CLI/service (default 90)")
    p_bootstrap.add_argument("--endpoint")
    p_bootstrap.add_argument("--token")
    p_bootstrap.set_defaults(func=cmd_bootstrap)

    p_init = sub.add_parser("init", help="detect CLI/version/service and write the state cache")
    p_init.add_argument("--refresh", action="store_true", help="no-op alias; init always refreshes")
    p_init.add_argument("--endpoint")
    p_init.add_argument("--token")
    p_init.set_defaults(func=cmd_init)

    p_state = sub.add_parser("state", help="print the cached state without probing")
    p_state.add_argument("--endpoint")
    p_state.add_argument("--token")
    p_state.set_defaults(func=cmd_state)

    p_doctor = sub.add_parser("doctor", help="health check using the cache")
    p_doctor.add_argument("--refresh", action="store_true", help="ignore the cache and re-probe")
    p_doctor.add_argument("--endpoint")
    p_doctor.add_argument("--token")
    p_doctor.set_defaults(func=cmd_doctor)

    p_resolve = sub.add_parser("resolve", help="resolve an object by name or ID")
    p_resolve.add_argument("kind", choices=sorted(LIST_ARGS))
    p_resolve.add_argument("query", nargs="?", default="")
    p_resolve.add_argument("--limit", type=int, default=20)
    p_resolve.add_argument("--refresh", action="store_true", help="room: refresh the cached room index first")
    p_resolve.add_argument("--endpoint")
    p_resolve.add_argument("--token")
    p_resolve.set_defaults(func=cmd_resolve)

    p_wait = sub.add_parser("wait-agent", help="wait until an agent is running")
    p_wait.add_argument("--id", required=True)
    p_wait.add_argument("--timeout", type=int, default=120)
    p_wait.add_argument("--interval", type=float, default=5.0)
    p_wait.add_argument("--contains", default="", help="expected text in agent get output")
    p_wait.add_argument("--endpoint")
    p_wait.add_argument("--token")
    p_wait.set_defaults(func=cmd_wait_agent)

    p_preflight = sub.add_parser("preflight-agent", help="check agents/team are runnable before tasks")
    p_preflight.add_argument("--id", action="append", default=[], help="agent ID; repeatable")
    p_preflight.add_argument("--team", help="check the lead and all members of this team")
    p_preflight.add_argument("--logs", type=int, default=80, help="recent log lines to inspect")
    p_preflight.add_argument("--endpoint")
    p_preflight.add_argument("--token")
    p_preflight.set_defaults(func=cmd_preflight_agent)

    p_monitor = sub.add_parser("monitor-task", help="poll a task and classify failures")
    p_monitor.add_argument("--task", required=True)
    p_monitor.add_argument("--timeout", type=int, default=900, help="total monitoring seconds (default 900)")
    p_monitor.add_argument("--interval", type=float, default=15.0, help="initial poll interval seconds")
    p_monitor.add_argument("--max-interval", type=float, default=120.0, help="backoff ceiling seconds")
    p_monitor.add_argument("--stale-after", type=int, default=4, help="unchanged checks before a stall warning")
    p_monitor.add_argument("--endpoint")
    p_monitor.add_argument("--token")
    p_monitor.set_defaults(func=cmd_monitor_task)

    p_verify = sub.add_parser("verify-task", help="verify task/room GUI-visibility prerequisites")
    p_verify.add_argument("--task", required=True)
    p_verify.add_argument("--team", help="expected source_team_id for a team room")
    p_verify.add_argument("--expect-assignment", choices=["agent", "room", "team"])
    p_verify.add_argument("--refresh-rooms", action="store_true", help="refresh the cached room index before checking")
    p_verify.add_argument("--endpoint")
    p_verify.add_argument("--token")
    p_verify.set_defaults(func=cmd_verify_task)

    p_rooms = sub.add_parser("rooms", help="cache room list once and query lightweight summaries")
    p_rooms.add_argument("--refresh", action="store_true", help="run room list once and rebuild the cache")
    p_rooms.add_argument("--query", default="", help="match title/id/description/member names")
    p_rooms.add_argument("--id", default="", help="exact room id(s), comma separated")
    p_rooms.add_argument("--direct", choices=["", "true", "false"], default="")
    p_rooms.add_argument("--type", default="", help="room type, e.g. on_demand / autonomous / free")
    p_rooms.add_argument("--limit", type=int, default=50, help="max results; 0 means all (default 50)")
    p_rooms.add_argument("--timeout", type=int, default=180, help="room list timeout seconds (default 180)")
    p_rooms.add_argument("--endpoint")
    p_rooms.add_argument("--token")
    p_rooms.set_defaults(func=cmd_rooms)

    p_chat = sub.add_parser("chat", help="send/follow a room with incremental message polling")
    p_chat.add_argument("--room", required=True)
    p_chat.add_argument("--sender-id", default="")
    p_chat.add_argument("--message", default="")
    p_chat.add_argument("--message-file", default="")
    p_chat.add_argument("--client-message-id", default="")
    p_chat.add_argument("--after-id", default="", help="baseline: only handle messages after this message id")
    p_chat.add_argument("--timeout", type=int, default=300, help="total follow seconds (default 300)")
    p_chat.add_argument("--interval", type=float, default=3.0, help="poll interval seconds (default 3)")
    p_chat.add_argument("--json", action="store_true", help="emit NDJSON events plus a final JSON summary")
    p_chat.add_argument("--endpoint")
    p_chat.add_argument("--token")
    p_chat.set_defaults(func=cmd_chat)

    p_run = sub.add_parser("run", help="run csgclaw-cli with safe global flags")
    p_run.add_argument("--table", action="store_true", help="use table output")
    p_run.add_argument("--endpoint")
    p_run.add_argument("--token")
    p_run.add_argument("--timeout", type=int, default=120)
    p_run.add_argument("args", nargs=argparse.REMAINDER)
    p_run.set_defaults(func=cmd_run)

    args = parser.parse_args()
    return args.func(args)


if __name__ == "__main__":
    raise SystemExit(main())
