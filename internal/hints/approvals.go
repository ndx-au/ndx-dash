package hints

var approvals = []Hint{
	{"approval.c1", "C1", "Review the lowest consequence class.", "A C1 action carries limited consequences.", "Scope still matters.", "Check the target.", "review", "yinyang", "review"},
	{"approval.c2", "C2", "Check operator authority.", "A privileged action.", "Caller identity and realm affect authorization.", "Verify the operator and scope.", "review", "yinyang", "review"},
	{"approval.c3", "C3", "Human review is required.", "A decision bound to a specific intent.", "A decision can be recorded only once.", "Compare the request and its consequences.", "review", "yinyang", "review"},
	{"approval.approved", "C3 approved", "Approval never dispatches the operation.", "The reviewer recorded consent.", "Execution is a separate action.", "Inspect the decision and replay rejection.", "review", "yinyang", "decision"},
}
