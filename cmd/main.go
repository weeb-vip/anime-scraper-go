package main

import (
	"os"

	"github.com/weeb-vip/anime-scraper-go/internal/commands"
)

func main() {
	os.Exit(commands.Execute(os.Args[1:]))
}
