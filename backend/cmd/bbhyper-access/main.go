// bbhyper-access verifies effective grants via a short-lived HTTPS session.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strings"
	"time"
)

func main() {
	origin := flag.String("server", "", "HTTPS origin of BBHyper")
	user := flag.String("user", "", "Username")
	search := flag.String("search", "", "Also search the organization's account directory")
	scopes := flag.Bool("inventory", false, "Show direct and inherited inventory access")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*origin, *user, *search, *scopes); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(origin, user, search string, scopes bool) (err error) {
	endpoint, err := url.Parse(origin)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil || origin != "https://"+endpoint.Host || user == "" {
		return errors.New("provide --server https://HOST[:PORT] and --user NAME")
	}
	in, err := os.Stdin.Stat()
	if err != nil || in.Mode()&os.ModeCharDevice != 0 {
		return errors.New("supply password on standard input from a protected pipe")
	}
	password, err := bufio.NewReader(io.LimitReader(os.Stdin, 8193)).ReadString('\n')
	if (err != nil && err != io.EOF) || len(password) == 0 || len(password) > 8192 {
		return errors.New("invalid password input")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 15 * time.Second, Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var session struct {
		User struct {
			ID           string   `json:"id"`
			Organization string   `json:"organizationId"`
			Permissions  []string `json:"permissions"`
		} `json:"user"`
		Token string `json:"csrfToken"`
	}
	request := func(method, path string, data []byte, out any) error {
		req, err := http.NewRequest(method, origin+"/api/v1/"+path, bytes.NewReader(data))
		if err != nil {
			return err
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		if session.Token != "" {
			req.Header.Set("X-CSRF-Token", session.Token)
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if out == nil && resp.StatusCode == 204 {
			return nil
		}
		if out == nil || resp.StatusCode != 200 {
			return fmt.Errorf("BBHyper HTTP %d", resp.StatusCode)
		}
		return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
	}
	data, err := json.Marshal(map[string]string{"username": user, "password": strings.TrimSuffix(strings.TrimSuffix(password, "\n"), "\r")})
	if err != nil {
		return err
	}
	if err = request("POST", "login", data, nil); err != nil {
		return err
	}
	if err = request("GET", "session", nil, &session); err != nil || session.Token == "" || session.User.ID == "" || session.User.Organization == "" {
		return errors.New("could not read authenticated session or confirm sign-out")
	}
	defer func() {
		if e := request("POST", "logout", nil, nil); e != nil {
			err = errors.Join(err, fmt.Errorf("sign-out: %w", e))
		}
	}()
	result := map[string]any{"user": session.User}
	if scopes {
		var items []struct {
			Power     bool     `json:"power,omitempty"`
			Delegated bool     `json:"delegated,omitempty"`
			Status    string   `json:"status,omitempty"`
			LastPower string   `json:"lastPower,omitempty"`
			Kind      string   `json:"kind"`
			ID        string   `json:"id"`
			Name      string   `json:"name"`
			Direct    []string `json:"direct"`
			Inherited []string `json:"inherited"`
		}
		if err = request("GET", "identity/access", nil, &items); err != nil {
			return err
		}
		result["inventory"] = items
	}
	if search != "" {
		var listing struct {
			Total    int `json:"total"`
			Accounts []struct {
				ID       string   `json:"id"`
				Username string   `json:"username"`
				Roles    []string `json:"roles"`
			} `json:"accounts"`
		}
		if err = request("GET", "identity/users?search="+url.QueryEscape(search), nil, &listing); err != nil {
			return err
		}
		result["directory"] = listing
	}
	return json.NewEncoder(os.Stdout).Encode(result)
}
