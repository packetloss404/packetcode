# Checking background work

## Job records

An **UNSAVED** row in Agent View means PacketCode tried to save a job record
and the write failed. It can appear on a completed job. A normal write waiting
for the debounce timer has no warning. Use `/jobs` to see the affected IDs.

After repairing storage, run `/jobs retry`. It writes the latest records of
affected jobs, without dispatching a job or collecting a result. A successful
save clears the badge. A later state update or shutdown also retries the write.

## Workflow receipt

Use `/workflows receipt <id>` for a live run in this process. The receipt shows
the original target and root, the first failed attempt (including recovered
failures), and every job including nested agents. **Unconfirmed at deadline** is historical. **Still stopping**
updates when a late worker exits. A result marked **consumed** can mean the
workflow waited for the job. **Delivered to** identifies a saved collection
and names the collector, which can be a grandparent. Reading the receipt
does not consume a result or reopen a session.

## Session health

Run `/sessions health` in the current chat. It checks for a writer holding
the save lock and for a change since this window loaded its copy. Another
idle window does not hold a save lock. Copy your draft before reloading a
changed chat.

The report compares saved cumulative usage with the same session's current
on-disk cost ledger, including the cache subsets. It never sums a truncated
list of recent receipts, uses context estimates as charges, or reconstructs
historical rates. A missing entry is different from a zero receipt.
A reset, an in-flight turn or a pending save can explain discrepancies.
Check again when idle. This command leaves both records untouched.

## Rewind coverage

Select a turn in `/rewind` to see the unique captured files and the limits
before confirming. Excluded shell paths count once per turn, including
unchanged ignored directories (one per directory), private paths or content,
unsupported file types, budget skips, ambiguous renames and failed stores.
Only totals survive the turn. A failed scan or a truncated count means
additional paths may be missing. Native edits retain their existing backup
rules. File restore still checks every recorded image for later changes.

## Remote jobs

Remote workers lease an exclusive SSH connection. Concurrent workers and the
foreground shell remain separate. PacketCode keeps one healthy idle connection
per computer for up to a minute. A new lease requires the same registration
and root, plus a fresh SFTP check. A changed registration invalidates the old
generation, including any old lease returned after the change.

A confirmed workflow stops if a registration grants it more authority
between stages. A tighter explicit target policy still applies.

Only the preflight can replace a stale connection. Tool calls, writes and
commands are never replayed after a lost reply. Check the remote state before
deciding whether another operation is appropriate. An interrupted or failed
lease is discarded. Nothing reconnects after PacketCode exits.
