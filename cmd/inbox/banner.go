package main

import (
	"fmt"
	"io"
)

const asciiLogo = `.---------.
|  +---------+
|  |         |
|  |         |
'--|       .-+
   |       |/
   +-------'`

func printBanner(out io.Writer, lang string) {
	tagline := "用文件委托任务，在同一处继续。"
	if lang == "en" {
		tagline = "Delegate in files, continue where you left off."
	}
	fmt.Fprintf(out, ` .---------.
 |  +---------+
 |  |         |   Inbox (%s)
 |  |         |   %s
 '--|       .-+
    |       |/
    +-------'

`, version, tagline)
}
