import { spawn } from 'node:child_process';
import { once } from 'node:events';

// fork() puts this supervisor in a separate group. Losing its private IPC
// connection means the installer exited, even when the worker received SIGKILL.
const stopGroup = () => process.kill(0, 'SIGKILL');
if (!process.connected) process.exit(1);
process.on('disconnect', stopGroup);

try {
  const [command, ...args] = process.argv.slice(2);
  const child = spawn(command, args, { stdio: 'inherit' });
  const [code] = await once(child, 'exit');
  process.exitCode = code ?? 1;
} catch (error) {
  console.error(error.message);
  process.exitCode = 1;
} finally {
  process.off('disconnect', stopGroup);
  if (process.connected) process.disconnect();
}
