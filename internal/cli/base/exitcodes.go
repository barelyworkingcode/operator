package base

type ExitCode struct {
	Code    int    `json:"code"`
	Name    string `json:"name"`
	Meaning string `json:"meaning"`
}

const (
	CodeOK                 = 0
	CodeFailed             = 1
	CodeUsage              = 2
	CodeNotFound           = 3
	CodeExists             = 4
	CodeRuntimeUnavailable = 5
	CodeInstallNeeded      = 6
	CodeTimedOut           = 7
	CodeNeedsYou           = 8
	CodeStalled            = 9
	CodeDead               = 10
	CodeNotRunning         = 11
	CodeQueued             = 12
	CodeForbidden          = 13
	CodeLoginNeeded        = 14
	CodeRestart            = 75
)

var ExitCodes = []ExitCode{
	{CodeOK, "ok", "the command ran and succeeded"},
	{CodeFailed, "failed", "the command ran and failed"},
	{CodeUsage, "usage", "bad verb, flag or argument"},
	{CodeNotFound, "not_found", "the named host, template, software entry, tool, session or folder does not exist"},
	{CodeExists, "exists", "the name is already taken"},
	{CodeRuntimeUnavailable, "runtime_unavailable", "the container runtime is missing or does not answer (`Docker is not running`, `Apple container is not running`); the hint is the command that starts or installs it on this OS; also, this node does not offer the isolation level a start needs (on the chief: op node set <name|local> --isolation <mode> --offers container=<engine>). A start also exits 5 when the target node is at its worker limit (op node set max-workers)."},
	{CodeInstallNeeded, "install_needed", "the host has no op, or its op is older than this caller accepts"},
	{CodeTimedOut, "timed_out", "wait or attach: the time limit passed first; the session is unchanged; a verb that waited on the owner's answer: nobody answered in time and the verb did not run"},
	{CodeNeedsYou, "needs_you", "wait: the session waits on a question of yours"},
	{CodeStalled, "stalled", "wait: the session stalled; nothing was done to it"},
	{CodeDead, "dead", "wait: the session's tool died"},
	{CodeNotRunning, "not_running", "send or attach to a session that has ended, or wait on one that exited: nothing was delivered or attached"},
	{CodeQueued, "queued", "send to an attached session: the message waits and is delivered after the detach"},
	{CodeForbidden, "forbidden", "a worker session ran a command that only the operator or a chief may run, or the owner answered no to a chief's ask; nothing was done"},
	{CodeLoginNeeded, "login_needed", "the call needs the operator and this caller has no login; nothing was done; ask the operator to run op owner login"},
	{CodeRestart, "restart", "node up --foreground --service: the node wrote a new build or was asked to restart and ended so its service manager starts it again"},
}
