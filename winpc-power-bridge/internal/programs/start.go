package programs

// startPreferBreakaway runs start with breakaway first. When that fails with
// an error that denied reports as "access denied", it runs start again without
// breakaway. brokeAway tells which of the two started the process.
//
// Why: CreateProcess with CREATE_BREAKAWAY_FROM_JOB fails with
// ERROR_ACCESS_DENIED when the caller's job does not allow breakaway. The
// Task Scheduler job of the agent (logon task, InteractiveToken) has no limit
// flags at all, so breakaway is never allowed there (measured on bwpc,
// 2026-12-02). That job also has no KILL_ON_JOB_CLOSE, and `schtasks /end`
// ends only the task's main process, so a child that stays in the job keeps
// running. Breakaway still matters in a job that allows it and kills its
// processes on close, for example the OpenSSH session job (BREAKAWAY_OK +
// KILL_ON_JOB_CLOSE).
func startPreferBreakaway(start func(breakaway bool) (Process, error), denied func(error) bool) (p Process, brokeAway bool, err error) {
	p, err = start(true)
	if err == nil {
		return p, true, nil
	}
	if !denied(err) {
		return Process{}, false, err
	}
	p, err = start(false)
	if err != nil {
		return Process{}, false, err
	}
	return p, false, nil
}
