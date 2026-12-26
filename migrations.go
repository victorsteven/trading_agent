// Package tradingagent holds the files that are built into the program.
package tradingagent

import "embed"

// Migrations holds the SQL files of the migrations folder.
//
//go:embed migrations
var Migrations embed.FS
