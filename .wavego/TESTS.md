local: http://127.0.0.1:7879
local-start: rm -rf /tmp/wavego-test-home && mkdir -p /tmp/wavego-test-home && touch /tmp/wavego-test-home/config.toml && go build -o /tmp/wavego-test-home/wavego ./cmd/wavego && WAVEGO_HOME=/tmp/wavego-test-home WAVEGO_CONFIG=/tmp/wavego-test-home/config.toml /tmp/wavego-test-home/wavego serve --addr 127.0.0.1:7879
seed: the app under test is a fresh build of this commit with an empty home in /tmp/wavego-test-home (no runs, flows, questions or tickets) and its own empty config; it is not the owner's real wavego. Never call port 7878: that is the owner's real page.

## read-api
kind: api
GET every page and JSON route of the app at the local URL: /, /overview, /flows, /questions, /tickets, /tests, /settings, /compare, and /api/queue, /api/overview, /api/flows, /api/questions, /api/tickets, /api/tests, /api/settings, /api/views, /api/compare. Then ask for things that do not exist: /runs/nope, /api/runs/nope, /api/runs/nope/1.1, /tests/nope, /api/tests/nope, and /tests/nope/files/x/../../../etc/passwd. Try the Overview's query parameters: bucket=hour, day, week, and a bad one (bucket=years, from after to).
Good: every page answers 200 with HTML that names the page; every /api route answers JSON that parses; unknown ids answer 404 with a short message, never a 500 or a Go stack trace; a path with .. never serves a file outside the run folder; a bad query parameter answers 400 with a message that says what is allowed.

## write-api
kind: api
Every POST route on this test instance (its home and config are throwaway): POST /api/settings with a valid change (read /api/settings first, change one number within its range, read it back), with a value out of range, with an unknown key, with a body that is not JSON; POST /api/views and /api/views/remove with a valid and a broken body; POST /api/flows with action preview and an empty plan list, and with an unknown action; POST /api/questions/nope/answer; POST /api/runs/nope/stop, /resume and /cancel; POST /api/pair and /api/devices/remove with an empty body. Also send each POST without the header or token the page uses for writes (read how the page's own forms call them first) and from a foreign Origin header.
Good: a valid settings change is saved and read back; every bad request answers 4xx with a message a person can act on, never a 500; nothing is written by a refused request (read back to check); a write without the page's guard or from a foreign origin is refused.
