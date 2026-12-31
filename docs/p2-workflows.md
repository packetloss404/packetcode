# Checking background work

## Job records

An **UNSAVED** row in Agent View means PacketCode tried to save a job record
and the write failed. It can appear on a completed job. A normal write waiting
for the debounce timer has no warning. Use `/jobs` to see the affected IDs.

After repairing storage, run `/jobs retry`. It writes the latest records of
affected jobs, without dispatching a job or collecting a result. A successful
save clears the badge. A later state update or shutdown also retries the write.
