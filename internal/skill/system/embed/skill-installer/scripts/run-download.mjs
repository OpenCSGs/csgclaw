import { execFileSync, spawn } from 'node:child_process';
import { once } from 'node:events';
import { join } from 'node:path';

export async function runDownload(command, args, cwd, timeoutMs = 120_000) {
  const windows = process.platform === 'win32';
  const child = spawn(command, args, { cwd, stdio: 'inherit', detached: !windows });
  const exited = once(child, 'exit');
  let stopReason;

  function stop(reason) {
    if (stopReason || !child.pid) return;
    stopReason = reason;
    try {
      if (windows) {
        const taskkill = join(process.env.SystemRoot, 'System32', 'taskkill.exe');
        execFileSync(taskkill, ['/PID', String(child.pid), '/T', '/F'], { stdio: 'pipe' });
      } else {
        // The downloader leads its own process group, including npm and Git children.
        process.kill(-child.pid, 'SIGKILL');
      }
    } catch (error) {
      if (error.code !== 'ESRCH') {
        stopReason += `; process tree cleanup failed: ${error.message}`;
        child.kill('SIGKILL');
      }
    }
  }

  const timer = setTimeout(() => stop(`Download timed out after ${timeoutMs} ms`), timeoutMs);
  const interrupt = () => stop('Download interrupted');
  process.on('SIGINT', interrupt);
  process.on('SIGTERM', interrupt);
  try {
    const [code, signal] = await exited;
    if (stopReason) throw new Error(stopReason);
    if (code !== 0) {
      const error = new Error(`${command} exited with ${signal || code}`);
      error.status = code;
      throw error;
    }
  } finally {
    clearTimeout(timer);
    process.off('SIGINT', interrupt);
    process.off('SIGTERM', interrupt);
  }
}
