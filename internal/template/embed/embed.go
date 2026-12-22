package templateembed

import "embed"

const (
	Root                = ""
	ManifestFileName    = "agent.toml"
	InstructionsDirName = "instructions"
	SkillsDirName       = "skills"
	MCPsDirName         = "mcps"
	MemoriesDirName     = "memories"
	MCPFileName         = "mcp.json"
	CodexManagerRoot    = "manager/codex"
	CodexWorkerRoot     = "worker/codex"
	DSHWorkerRoot       = "worker/dsh"
)

//go:embed manager/codex worker/codex worker/dsh
var runtimeTemplateFS embed.FS

// Fingerprint of the v0.12.0 Manager instructions, including the final newline.
const LegacyManagerSize = 3479
const LegacyManagerDigest = "5c60678e62a24a5b94f58ec2d34b5558ba3f2ee7da9725ac990b05638277a71b"
