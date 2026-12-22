// Recognize a long file via the enterprise endpoint. Returns all matches
// (multiple chunks may match different songs).
//
//	AUDD_API_TOKEN=your-token go run examples/recognize_enterprise/main.go https://example.com/long.mp3
package main

import (
	"fmt"
	"log"
	"os"

	audd "github.com/AudDMusic/audd-go"
)

func main() {
	if len(os.Args) < 2 {
		log.Fatalf("usage: %s <url-or-path>", os.Args[0])
	}
	client := audd.NewClient("") // reads AUDD_API_TOKEN: the "test" token is for the standard endpoint
	defer func() { _ = client.Close() }()

	limit := 1 // recognize at most one chunk while you try it out
	matches, err := client.RecognizeEnterprise(os.Args[1], &audd.EnterpriseOptions{
		Limit: &limit,
	})
	if err != nil {
		log.Fatal(err)
	}
	for i, m := range matches {
		start := "position unknown"
		if m.StartSeconds != nil {
			start = fmt.Sprintf("starts at %g s", *m.StartSeconds) // in your file
		}
		fmt.Printf("%d. %s — %s (%s)\n", i+1, m.Artist, m.Title, start)
	}
}
