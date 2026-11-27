# JarPilot v0.66.2 Release Notes

Two fixes. On a slow line, a transfer through the parent no longer shows a child's machines offline. On Windows, when antivirus blocks an uploaded file, the message names the machine and the file and explains what to do.

## Highlights

- **Fixed: every machine of a child shown offline during a transfer through the parent on a slow line:**
  - The symptom: while a JAR or file was uploaded through the parent to a child's machine, every machine of that child showed offline and its group "未连接" (not connected) until the transfer ended. Upgrading the child Server, upgrading Agents through the parent and downloading files from a child's machine did the same. The child and its Agents stayed connected throughout.
  - The cause: the parent reads the child's machine list every 3 seconds. With the line full of the forwarded file, a read took longer than 20 seconds, and older versions took one such timeout to mean the child was unreachable.
  - Now: when a read only times out, and the child answered within the last 30 seconds or a transfer is in progress, the parent keeps showing what it last read. A child that refuses the connection, answers with an error or rejects the account is still shown as not connected at once.
- **Windows: antivirus blocking an uploaded file is explained:**
  - When Microsoft Defender or other antivirus judged an uploaded file a virus or potentially unwanted software, older versions showed only the Windows error, `open …\uploads\….bin: Operation did not complete successfully because the file contains a virus or potentially unwanted software`.
  - The message now names the machine whose antivirus blocked which file, and how to let it through. Waiting does not help here, so the Server does not wait and reports it at once.
  - Covered: every file uploaded in chunks; the new program staged, checked and test-run in a Server upgrade; the new program extracted, checked and test-run in an Agent upgrade; middleware programs the Agent test-runs.
  - When a child upgrade through the parent is refused this way, the parent explains that the child machine's antivirus blocked it, even when an older child replies with the raw Windows error.

Full list: [CHANGELOG](https://github.com/xy-xxy/jarpilot/blob/v0.66.2/CHANGELOG.md) (Chinese).

## When antivirus blocks a file

JarPilot programs are not code-signed and are easily misdetected. On the machine that blocked it:

1. Check the file against `SHA256SUMS` in the release assets (`certutil -hashfile <file> SHA256`) to confirm it was not changed.
2. In "Windows Security → Virus & threat protection → Protection history", find the entry and choose "Allow on device".
3. In "Virus & threat protection settings → Exclusions", add the Server's (or Agent's) data directory and program directory, or run `Add-MpPreference -ExclusionPath "<directory>"` in an administrator PowerShell.
4. Retry.

Adding the exclusions is recommended anyway: the same misdetection can quarantine the installed program during a scheduled scan and stop the service. You can also report the false positive to Microsoft at <https://www.microsoft.com/wdsi/filesubmission>.

## Upgrade notes

- **Upgrade the Server first, then the Agents**, and keep the original `--data-dir`. The Agent only changes messages and need not be upgraded.
- The offline display on a slow line is fixed by **upgrading the parent Server**; the child and the Agents need not be upgraded. The trade-off is that a child that really drops off is flagged later:
  - with no transfer running, after about 45 seconds instead of about 25;
  - with a transfer running, only once that transfer fails.
- The new antivirus message appears once the machine where the block happens runs 0.66.2. For a child upgrade through the parent, a 0.66.2 parent is enough.
  - If the upgrade of a Server to 0.66.2 is itself blocked, it still shows the raw Windows error. Follow the steps above.
  - An Agent upgrade is carried out by the Agent already on the machine, so the upgrade to 0.66.2 still shows the old message.
- From 0.66.0 or older, read the [v0.66.1](https://github.com/xy-xxy/jarpilot/releases/tag/v0.66.1) upgrade notes first: role permissions were split, and rolling back needs the earlier `roles.json`.

## Not verified

- The antivirus message on a real Windows machine. The tests that recognise the Windows errors only run on Windows and were only cross-compiled here. The test of the parent rewording a child's reply uses the error text from the user's report.
- The slow-line fix was reproduced and verified only in a Linux VM throttled with `tc netem`, not on a real slow line.

## Assets and validation

Built with Go 1.20.14 and `CGO_ENABLED=0`. Assets include 12 Server/Agent binaries for Windows, Linux, and macOS, four offline Agent installation archives, and `SHA256SUMS`.

All of the following passed:

- All Go tests, race checks, and Windows and Linux compile checks
- 44 browser regression tests and 108 end-to-end checks
- 16 child Server end-to-end checks, run with a child on this version, on v0.66.1 and on v0.65.1
- 96 checks in each direction mixed with the v0.66.1 Server or Agent
- Server and Agent upgrades from v0.66.1, with services kept running and a failed start rolled back
- A 6 MB JAR sent through the parent to a child's machine over a line throttled to 400 kbit/s in a Linux VM: before the fix the child's machines showed offline for 76 seconds; after it they stayed online throughout and the JAR arrived intact

Everything except the last item ran on macOS. Cross-compilation is not runtime validation on every target OS.
