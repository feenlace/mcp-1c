package configure

import "os"

func openClaudeAccountHome(path string) (*os.File, error) { return openClientRoot(path) }
