# How light the pages are

`TestPagesStayLight` (in `cmd/uidev`) serves five pages from the made-up data of `cmd/uidev` and fails when a page passes a limit. Run it with `go test ./cmd/uidev -run TestPagesStayLight -v` to see the table.

For each page it measures:

- **html**: the HTML, gzipped, in bytes.
- **own**: all styles, scripts and fonts the page loads from Zmora, gzipped, in bytes. The fonts are every one the style sheet names; a browser may fetch fewer.
- **reqs**: the requests a first visit needs: the page and each of those files.
- **median**: the median time to make the page over 20 runs, with no network in between.

## Measured

Measured on 2026-12-27, on the machine this was written on. Times change from run to run and from machine to machine, and the board with many tasks changed most.

| page | html | own | reqs | median |
|---|---|---|---|---|
| chat | 5436 | 146793 | 12 | 0.6 to 1.1 ms |
| board, many tasks (200) | 12637 | 146793 | 12 | 18 to 46 ms |
| finished task | 7067 | 146793 | 12 | 1.4 to 4.9 ms |
| costs | 7271 | 146793 | 12 | 1.4 to 8.6 ms |
| settings | 12572 | 146793 | 12 | 9 to 20 ms |

## Limits

Sizes are about 15% above what was measured. Times are at least five times the slowest median seen, so a busy machine does not fail the test. Requests are two above.

| page | html | own | reqs | median |
|---|---|---|---|---|
| chat | 6300 | 169000 | 14 | 6 ms |
| board, many tasks | 14600 | 169000 | 14 | 250 ms |
| finished task | 8200 | 169000 | 14 | 30 ms |
| costs | 8400 | 169000 | 14 | 50 ms |
| settings | 14500 | 169000 | 14 | 120 ms |

The limits are there so a page does not grow heavy or slow a little at a time without anyone deciding it should. If a change needs more, measure again, change the limit in `cmd/uidev/light_test.go` and this page together, and say why.
