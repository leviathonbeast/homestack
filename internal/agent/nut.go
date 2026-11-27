package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
)

// nutClient speaks NUT's network protocol to upsd (on localhost): the
// structured lists the UPS page shows, and changes made as Homestack's own
// NUT user. upsrw and upscmd would take its password as an argument, which
// every user on the server can read in the process list; here it only goes
// over the local socket.
type nutClient struct {
	conn net.Conn
	r    *bufio.Reader
}

// nutErr is upsd's "ERR <code>".
type nutErr struct{ code string }

func (e nutErr) Error() string {
	if s := nutErrText[e.code]; s != "" {
		return s
	}
	return "upsd answered " + e.code
}

var nutErrText = map[string]string{
	"ACCESS-DENIED":        "NUT refused: Homestack's NUT user isn't allowed to do that. Rerun deploy/debian/ups/install.sh to set it up again.",
	"INVALID-PASSWORD":     "NUT refused Homestack's password. Rerun deploy/debian/ups/install.sh to set it up again.",
	"CMD-NOT-SUPPORTED":    "The UPS doesn't support that command.",
	"VAR-NOT-SUPPORTED":    "The UPS doesn't have that setting.",
	"READONLY":             "The UPS doesn't let that setting be changed.",
	"INVALID-VALUE":        "The UPS refused that value.",
	"INVALID-ARGUMENT":     "The UPS refused that value.",
	"SET-FAILED":           "The UPS didn't take the change.",
	"INSTCMD-FAILED":       "The UPS didn't carry out the command.",
	"DATA-STALE":           "NUT hasn't heard from the UPS lately (check its USB cable).",
	"DRIVER-NOT-CONNECTED": "NUT's driver isn't connected to the UPS (check its USB cable, then restart nut-driver.target).",
	"UNKNOWN-UPS":          "upsd doesn't know that UPS.",
	"FAILED":               "The UPS said that didn't work.",
	"UNKNOWN":              "The UPS didn't say whether that worked.",
}

func (a *Agent) nutAddr() string {
	if a.opt.NUTAddr != "" {
		return a.opt.NUTAddr
	}
	return "127.0.0.1:3493"
}

func (a *Agent) nutDial(ctx context.Context) (*nutClient, error) {
	d := net.Dialer{Timeout: 3 * time.Second}
	c, err := d.DialContext(ctx, "tcp", a.nutAddr())
	if err != nil {
		return nil, fmt.Errorf("can't reach upsd at %s: %w", a.nutAddr(), err)
	}
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	return &nutClient{conn: c, r: bufio.NewReader(c)}, nil
}

func (n *nutClient) close() {
	_, _ = n.conn.Write([]byte("LOGOUT\n"))
	_ = n.conn.Close()
}

func (n *nutClient) readLine() (string, error) {
	line, err := n.r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// do sends one line and returns the one-line answer; ERR is an error.
func (n *nutClient) do(line string) (string, error) {
	if strings.ContainsAny(line, "\r\n") {
		return "", errors.New("a NUT command can't contain a line break")
	}
	if _, err := n.conn.Write([]byte(line + "\n")); err != nil {
		return "", err
	}
	ans, err := n.readLine()
	if err != nil {
		return "", err
	}
	if code, ok := strings.CutPrefix(ans, "ERR "); ok {
		return "", nutErr{strings.Fields(code)[0]}
	}
	return ans, nil
}

// list runs "LIST <what>" and returns each answer line's fields, quotes
// removed ("VAR ups battery.charge "100"" is [VAR ups battery.charge 100]).
func (n *nutClient) list(what string) ([][]string, error) {
	first, err := n.do("LIST " + what)
	if err != nil {
		return nil, err
	}
	if first != "BEGIN LIST "+what {
		return nil, fmt.Errorf("upsd answered %q to LIST %s", first, what)
	}
	var out [][]string
	for {
		line, err := n.readLine()
		if err != nil {
			return nil, err
		}
		if line == "END LIST "+what {
			return out, nil
		}
		out = append(out, nutFields(line))
	}
}

// get runs "GET <what>" and returns the answer's fields after the echo of
// what was asked ("GET DESC ups x" -> "DESC ups x "text"" -> [text]).
func (n *nutClient) get(what string) ([]string, error) {
	ans, err := n.do("GET " + what)
	if err != nil {
		return nil, err
	}
	f, asked := nutFields(ans), strings.Fields(what)
	if len(f) < len(asked) {
		return nil, fmt.Errorf("upsd answered %q to GET %s", ans, what)
	}
	return f[len(asked):], nil
}

// login authenticates as Homestack's NUT user, with its password from the
// file deploy/debian/ups/install.sh keeps for the agent only.
func (n *nutClient) login(user, password string) error {
	if _, err := n.do("USERNAME " + user); err != nil {
		return err
	}
	_, err := n.do("PASSWORD " + password)
	return err
}

// tracked sends a SET VAR or INSTCMD and waits for the UPS's own answer
// (NUT's tracking), not just upsd's acceptance of the request.
func (n *nutClient) tracked(line string) error {
	tracking := true
	if _, err := n.do("SET TRACKING ON"); err != nil {
		tracking = false // an older upsd: its OK is all there is
	}
	ans, err := n.do(line)
	if err != nil {
		return err
	}
	id, ok := strings.CutPrefix(ans, "OK TRACKING ")
	if !tracking || !ok {
		return nil
	}
	for range 40 {
		res, err := n.do("GET TRACKING " + id)
		if err != nil {
			return err
		}
		if res != "PENDING" {
			return nil // SUCCESS; a failure came back as ERR above
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("the UPS hasn't answered yet; check again in a moment")
}

// nutFields splits an answer line on spaces, with "quoted" values (which
// escape \" and \\) kept whole.
func nutFields(line string) []string {
	var out []string
	var b strings.Builder
	in, esc, has := false, false, false
	for _, r := range line {
		switch {
		case esc:
			b.WriteRune(r)
			esc = false
		case in && r == '\\':
			esc = true
		case r == '"':
			in, has = !in, true
		case r == ' ' && !in:
			if has || b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
				has = false
			}
		default:
			b.WriteRune(r)
		}
	}
	if has || b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

func nutQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// nutPassword is Homestack's NUT password ("" when it isn't set up).
func (a *Agent) nutPassword() string {
	p := a.opt.NUTPassword
	if p == "" {
		p = "/etc/nut/homestack.password"
	}
	b, err := os.ReadFile(a.sys(p))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}
