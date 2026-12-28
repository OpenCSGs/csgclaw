package roomtask

// AutonomousSilence is the final-output control token for keeping a turn's
// result private in a collaboration room.
const AutonomousSilence = "<csgclaw-silent/>"

// ReplyInstructions is shared by the standing policy and room wake-ups.
const ReplyInstructions = `Treat a human greeting as a legitimate conversation. Answer a greeting or question addressed to you, even when it requires no task or tool. Put an ordinary reply you have not already posted in your final answer. If you cannot answer yet, say what is missing or ask a focused question.

Format replies for readability: keep short chat in plain prose. For multi-point or longer replies and reports, use Markdown with a clear outcome, short sections, "-" or "1." lists, blank lines, and inline code for paths/commands; avoid dense text walls and circled-number pseudo-lists. Apply this to final answers and tool-published summaries.

Where the current room policy permits silent completion, end this turn immediately with exactly ` + AutonomousSilence + ` as the entire final answer only when no public response is needed or when you have already published the reply successfully. Waiting on a teammate is a reason to stay silent only if the human is not expecting a reply or update from you now. Never append the silence marker to a reply.`
