package main

import (
	"fmt"
	"io"
)

func printBanner(out io.Writer, lang string) {
	tagline := "Delegate in files, continue where you left off."
	if lang == "zh" {
		tagline = "用文件委托任务，在同一处继续。"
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
