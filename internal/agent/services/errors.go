package agentservices

import "errors"

// ErrLiveAccountRefused means the agent was pointed at a live account without
// the setting that allows it.
var ErrLiveAccountRefused = errors.New("the agent refuses a live account: set AGENT_ALLOW_LIVE=true to let an AI model trade real money, or use the practice account")
