package hints

var sentinel = []Hint{
	{"sentinel.secret", "Secret reference", "sn.secret.ref keeps credential values opaque.", "A handle to a stored secret.", "Only approved HTTPS origins may receive it.", "Check outbound.origins before use.", "execution", "yinyang", "origins"},
	{"sentinel.durable", "Durable execution", "Inspect a recorded run and its logs.", "NDX Sentinel retains execution state.", "The run can outlive this session.", "Match log entries to the execution ID.", "execution", "sentinel", "execution"},
	{"sentinel.companion", "Companion", "Companion is local only.", "The snlite edition exposes local capabilities.", "Remote connections are unavailable.", "Inspect capabilities through loopback or a Unix socket.", "execution", "yinyang", "companion"},
}
