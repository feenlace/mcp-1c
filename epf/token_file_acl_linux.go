package epf

import "github.com/feenlace/mcp-1c/internal/profile"

func privateCodeFileACL(fd int) bool { return profile.CheckClientDescriptorACL(fd) }
