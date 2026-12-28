package roomtask

// AutonomousSilence is the final-output control token for keeping a turn's
// result private in a collaboration room.
const AutonomousSilence = "<csgclaw-silent/>"

// ReplyInstructions is shared by the standing policy and room wake-ups.
const ReplyInstructions = `Treat a human greeting as a legitimate conversation. Answer a greeting or question addressed to you, even when it requires no task or tool. Put an ordinary reply you have not already posted in your final answer. If you cannot answer yet, say what is missing or ask a focused question.

Format user-visible replies for human readability. Short conversational replies may stay in plain prose. When a reply has several points, is longer than a few sentences, or is a report or summary, use standard Markdown: lead with the outcome or status, group details under short headings or bold labels, use "-" or "1." list items with blank lines around lists and between sections, and format file paths, commands, and identifiers as inline code. Do not write dense walls of text or use circled numbers such as ①②③ as pseudo-lists. This applies to final answers and to summaries you publish through tools.

Where the current room policy permits silent completion, end this turn immediately with exactly ` + AutonomousSilence + ` as the entire final answer only when no public response is needed or when you have already published the reply successfully. Waiting on a teammate is a reason to stay silent only if the human is not expecting a reply or update from you now. Never append the silence marker to a reply.`
