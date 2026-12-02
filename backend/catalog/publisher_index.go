package catalog

import (
	"html"
	"regexp"
	"strings"
)

var (
	publisherRow  = regexp.MustCompile(`(?is)<tr\b[^>]*>(.*?)</tr>`)
	publisherCell = regexp.MustCompile(`(?is)<td\b[^>]*>(.*?)</td>`)
	publisherTag  = regexp.MustCompile(`<[^>]*>`)
)

func publisherRows(body []byte) [][]string {
	var rows [][]string
	for _, row := range publisherRow.FindAllSubmatch(body, -1) {
		var cells []string
		for _, cell := range publisherCell.FindAllSubmatch(row[1], -1) {
			plain := html.UnescapeString(publisherTag.ReplaceAllString(string(cell[1]), " "))
			cells = append(cells, strings.Join(strings.Fields(plain), " "))
		}
		rows = append(rows, cells)
	}
	return rows
}
