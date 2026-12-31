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
the original target and root, the first failed step, and every job including
nested agents. **Unconfirmed at deadline** is historical. **Still stopping**
updates when a late worker exits. A result marked **consumed** can mean the
workflow waited for the job. **Delivered to** identifies a saved collection
and names the collector, which can be a grandparent. Reading the receipt
does not consume a result or reopen a session.
