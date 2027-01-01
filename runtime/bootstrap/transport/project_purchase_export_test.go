package transport

// Keep the project fixture external: its runtimehost imports this package.
// This constructor exists only in the test build.
func NewAgentActionAdapterForTest(actions agentTaskActionService) agentTaskToolActionAdapter {
	return agentTaskToolActionAdapter{actions: actions}
}
