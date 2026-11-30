package registration

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
)

type PullRequest struct {
	Number     int    `json:"number"`
	Head       string `json:"head"`
	Capability string `json:"capability,omitempty"`
}

type Obligation struct {
	Receipt
	Status string `json:"status"`
}

type Snapshot struct {
	Provider    string       `json:"provider"`
	Target      string       `json:"target"`
	PR          PullRequest  `json:"pullRequest"`
	Impact      string       `json:"impact"`
	Obligations []Obligation `json:"obligations"`
}

func discover(data []byte, store, provider, target string) (any, error) {
	var pr PullRequest
	if err := decode(data, &pr); err != nil {
		return nil, err
	}
	return Pin(store, provider, target, pr)
}

type Population struct {
	Cursor           int    `json:"-"`
	SnapshotRevision string `json:"snapshotRevision"`
	Snapshot
}

func Pin(store, provider, target string, pr PullRequest) (Population, error) {
	return PinAt(store, provider, target, pr, -1)
}

// PinAt replays through a particular acknowledged publication. A negative
// cursor selects the latest population; retries append no journal entry.
func PinAt(store, provider, target string, pr PullRequest, cursor int) (Population, error) {
	if pr.Number <= 0 || !revision.MatchString(pr.Head) || (pr.Capability != "" && !name.MatchString(pr.Capability)) {
		return Population{}, errors.New("expected a positive PR number, immutable head and optional capability")
	}
	if !repo.MatchString(provider) || !name.MatchString(target) {
		return Population{}, errors.New("invalid provider or target")
	}
	history, err := load(store)
	if err != nil {
		return Population{}, err
	}
	s := Snapshot{provider, target, pr, "unknown", []Obligation{}}
	if cursor >= 0 && cursor < len(history.Publications) {
		history.Publications = history.Publications[:cursor]
	}
	index := history.current()
	var keys []string
	for key, item := range index {
		r := item.Registration
		if !item.Retired && r.Provider == provider && r.Target == target && (pr.Capability == "" || r.Capability == "" || r.Capability == pr.Capability) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		s.Obligations = append(s.Obligations, Obligation{index[key], "unverified"})
	}
	if len(keys) > 0 {
		s.Impact = "unverified"
	}
	encoded, err := json.Marshal(s)
	if err != nil {
		return Population{}, err
	}
	return Population{Cursor: len(history.Publications), SnapshotRevision: digest(encoded), Snapshot: s}, nil
}

// Lookup returns an in-scope receipt and the population revision it was selected from.
func Lookup(store, provider, target string, pr PullRequest, identity string) (Receipt, string, error) {
	pop, err := Pin(store, provider, target, pr)
	if err != nil {
		return Receipt{}, "", err
	}
	for _, item := range pop.Obligations {
		if item.Identity() == identity {
			return item.Receipt, pop.SnapshotRevision, nil
		}
	}
	return Receipt{}, "", fmt.Errorf("no active registration %q in this PR population", identity)
}

// Run handles the three stdin/stdout registration entry points.
func Run(args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: rv registration preview|publish|discover")
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	var store, signers, provider, target string
	switch args[0] {
	case "preview":
	case "publish", "discover":
		f.StringVar(&store, "store", "", "operator-controlled registry directory")
		if args[0] == "publish" {
			f.StringVar(&signers, "signers", "", "operator-controlled OpenSSH allowed signers file")
		} else {
			f.StringVar(&provider, "provider", "", "provider repository")
			f.StringVar(&target, "target", "", "release target")
		}
	default:
		return fmt.Errorf("unknown registration operation %q", args[0])
	}
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 || (args[0] != "preview" && store == "") || (args[0] == "publish" && signers == "") {
		return errors.New("missing or unexpected registration arguments")
	}
	const maxInput = 1 << 20
	data, err := io.ReadAll(io.LimitReader(in, maxInput+1))
	if err != nil {
		return err
	}
	if len(data) > maxInput {
		return errors.New("registration input exceeds 1 MiB")
	}
	var result any
	switch args[0] {
	case "preview":
		var proposed publication
		proposed, err = parsePublication(data)
		if err != nil {
			return err
		}
		result = struct {
			Preview any `json:"preview"`
		}{proposed.receipt()}
	case "publish":
		result, err = publish(data, store, signers)
	case "discover":
		result, err = discover(data, store, provider, target)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(result)
}
