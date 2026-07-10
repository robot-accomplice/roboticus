# live system-under-test registry
instance: roboticus-dev  |  dir: ~/.roboticus-dev  |  start: go run . serve  |  from-source
status: NOT-STARTED (start at first Prober tick; single-instance rule: stop any running daemon first)
owner: orchestrator (systematic interface walk) + prober (adversarial traffic)
guard: NEVER ~/.roboticus (prod/Duncan). ONE daemon at a time EVER.
