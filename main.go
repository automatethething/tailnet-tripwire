package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"time"
)

var localIP = netip.AddrFrom4([4]byte{127, 0, 0, 1}).String()

const window = time.Minute

type event struct {
	Time   time.Time `json:"time"`
	Source string    `json:"source"`
	Port   int       `json:"port"`
}

func listen(addr string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != localIP {
		return nil, errors.New("listener must use explicit IPv4 loopback")
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return nil, errors.New("listener port must be numeric and in range")
	}
	return net.Listen("tcp4", addr)
}

func activatedListener() (net.Listener, error) {
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		return nil, errors.New("expected exactly one socket from systemd")
	}
	f := os.NewFile(3, "systemd-listener")
	defer f.Close()
	l, err := net.FileListener(f)
	if err != nil {
		return nil, err
	}
	if addr, ok := l.Addr().(*net.TCPAddr); !ok || (addr.Port != 22 && addr.Port != 443) {
		l.Close()
		return nil, errors.New("expected a TCP listener on port 22 or 443")
	}
	return l, nil
}

func serve(l net.Listener, queue chan<- event) error {
	port := l.Addr().(*net.TCPAddr).Port
	seen := make(map[netip.Addr]struct{})
	var resetAt time.Time
	var dropped uint64
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		source := c.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap()
		c.Close() // Do not read from or write to the decoy socket.
		now := time.Now()
		if !now.Before(resetAt) {
			if dropped > 1 {
				log.Printf("previous alert window dropped %d alerts", dropped)
			}
			clear(seen)
			resetAt = now.Add(window)
			dropped = 0
		}
		if _, repeat := seen[source]; repeat {
			continue
		}
		// ponytail: a fixed one-minute window caps memory and alert volume.
		if len(seen) < 64 {
			select {
			case queue <- event{Time: now.UTC(), Source: source.String(), Port: port}:
				seen[source] = struct{}{}
				continue
			default:
			}
		}
		if dropped == 0 {
			log.Print("alert dropped: queue or alert window full")
		}
		dropped++
	}
}

func validateRelay(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Hostname() != localIP || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("relay must be an IPv4 loopback HTTP URL without credentials, query, or fragment")
	}
	if port, err := strconv.ParseUint(u.Port(), 10, 16); err != nil || port == 0 {
		return errors.New("relay requires an explicit nonzero numeric port")
	}
	return nil
}

var client = &http.Client{
	Timeout: 2 * time.Second,
	Transport: &http.Transport{
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 16 << 10,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func post(relay string, hit event) error {
	if err := validateRelay(relay); err != nil {
		return err
	}
	body, err := json.Marshal(hit)
	if err != nil {
		return err
	}
	r, err := client.Post(relay, "application/json", bytes.NewReader(body))
	if err != nil {
		return errors.New("cannot reach local relay")
	}
	defer r.Body.Close()
	if r.StatusCode < 200 || r.StatusCode >= 300 {
		return fmt.Errorf("local relay returned HTTP %d", r.StatusCode)
	}
	return nil
}

func main() {
	addr := flag.String("listen", localIP+":22222", "explicit IPv4 loopback address and port")
	relay := flag.String("relay", "", "local HTTP notification relay URL")
	activation := flag.Bool("systemd", false, "inherit the dedicated systemd listener on port 22 or 443")
	journal := flag.Bool("journal", false, "emit events locally instead of using an HTTP relay")
	flag.Parse()
	if *journal && *relay != "" {
		log.Fatal("choose either -journal or -relay")
	}
	if !*journal {
		if err := validateRelay(*relay); err != nil {
			log.Fatal(err)
		}
	}
	var l net.Listener
	var err error
	if *activation {
		l, err = activatedListener()
	} else {
		l, err = listen(*addr)
	}
	if err != nil {
		log.Fatal("cannot open listener: ", err)
	}
	queue := make(chan event, 16)
	go func() {
		for hit := range queue {
			if *journal {
				data, _ := json.Marshal(hit)
				log.Printf("tripwire hit: %s", data)
			} else if err := post(*relay, hit); err != nil {
				log.Printf("alert delivery failed: %v", err)
			}
		}
	}()
	log.Printf("tripwire listening on %s", l.Addr())
	log.Fatal(serve(l, queue))
}
