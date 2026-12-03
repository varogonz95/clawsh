package service

// Install creates the logon task and starts it now. There is no restart on
// crash: scheduled tasks don't supervise a detached process. Nor can the task
// stop an agent it started earlier (that one is detached), so a re-run while
// one is up leaves it running with its old arguments: the new one can't bind
// the port and exits. The caller tells the user to stop the old one.
func Install(o Options, e Env) error {
	args, err := SchtasksCreateArgs(o)
	if err != nil {
		return err
	}
	if err := e.run("schtasks", args...); err != nil {
		return err
	}
	return e.run("schtasks", "/Run", "/TN", Name)
}

// Uninstall deletes the task. A running agent keeps running until it exits.
func Uninstall(e Env) error {
	return e.run("schtasks", "/Delete", "/F", "/TN", Name)
}
