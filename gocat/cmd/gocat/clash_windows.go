package main

import "gocat/internal/clash"

func init() { modules["clash"] = clash.Serve }
