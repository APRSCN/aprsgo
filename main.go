// Command aprsgo runs an APRS-IS server
package main

import (
	"embed"
	"log"
	"os"

	"github.com/APRSCN/aprsgo/internal/app"
)

//go:embed config.yaml all:web/dist
var files embed.FS

func main() {
	if err := app.Run(os.Args[1:], files); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
