package main

import (
	"fmt"
	"io"

	"github.com/inbox-dev/inbox/internal/i18n"
)

func printBanner(out io.Writer, lang string) {
	tagline := i18n.T(lang, "cli.banner.tagline")
	fmt.Fprintf(out, ` .---------.
 |  +---------+
 |  |         |   Inbox (%s)
 |  |         |   %s
 '--|       .-+
    |       |/
    +-------'

`, version, tagline)
}
