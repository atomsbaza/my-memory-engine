package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/atomsbaza/my-memory-engine/internal/priv"
	"github.com/atomsbaza/my-memory-engine/internal/store"
)

func cmdKey(e *Env, c command, argv []string) int {
	if len(argv) == 0 {
		printCommandHelp(e, c, e.Stderr)
		return ExitGuard
	}
	switch argv[0] {
	case "init":
		return e.keyInit(c, argv[1:])
	case "status":
		return e.keyStatus(c, argv[1:])
	default:
		fmt.Fprintf(e.Stderr, "mem key: ไม่รู้จัก %q (ใช้ init หรือ status)\n", argv[0])
		printCommandHelp(e, c, e.Stderr)
		return ExitGuard
	}
}

func (e *Env) keyInit(c command, argv []string) int {
	fs := e.flagSet(c)
	outPath := fs.String("out", "", "path สำหรับเก็บ secret key (default: <home>/.memory/age.key)")
	if _, code, stop := e.parseArgs(c, fs, argv); stop {
		return code
	}
	root, err := e.root()
	if err != nil {
		return e.fail(err)
	}
	target := *outPath
	if target == "" {
		target = priv.DefaultKeyPath(root)
	} else {
		var eerr error
		target, eerr = store.ExpandPath(target)
		if eerr != nil {
			return e.fail(eerr)
		}
	}
	recipient, secretKey, err := priv.GenerateIdentity()
	if err != nil {
		return e.fail(err)
	}
	if err := priv.WriteKeyFile(target, secretKey); err != nil {
		return e.fail(err)
	}
	fmt.Fprintf(e.Stdout, "recipient: %s\n", recipient)
	fmt.Fprintf(e.Stdout, "key_file:  %s (0600)\n", target)
	fmt.Fprintf(e.Stdout, "export MEM_AGE_RECIPIENT=%s\n", recipient)
	fmt.Fprintf(e.Stdout, "export MEM_AGE_KEY_FILE=%s\n", target)
	return ExitOK
}

type keyStatusReport struct {
	RecipientsConfigured int      `json:"recipients_configured"`
	Recipients           []string `json:"recipients"`
	KeyEnvSet            bool     `json:"key_env_set"`
	KeyFileEnv           string   `json:"key_file_env,omitempty"`
	DefaultKeyFile       string   `json:"default_key_file"`
	DefaultKeyExists     bool     `json:"default_key_exists"`
	IdentitiesLoaded     int      `json:"identities_loaded"`
	PrivateRecords       int      `json:"private_records"`
	EncryptedRecords     int      `json:"encrypted_records"`
	DecryptOK            int      `json:"decrypt_ok"`
	DecryptErrors        []string `json:"decrypt_errors"`
}

func (e *Env) keyStatus(c command, argv []string) int {
	fs := e.flagSet(c)
	asJSON := fs.Bool("json", false, "พิมพ์เป็น JSON document เดียว")
	if _, code, stop := e.parseArgs(c, fs, argv); stop {
		return code
	}
	root, err := e.root()
	if err != nil {
		return e.fail(err)
	}
	recs, err := e.scan(root)
	if err != nil {
		return e.fail(err)
	}

	recips := priv.RecipientsFromEnv()
	if recips == nil {
		recips = []string{}
	}
	defPath := priv.DefaultKeyPath(root)
	_, defStatErr := os.Stat(defPath)
	ids, idErr := priv.IdentitiesFromEnv()

	rep := keyStatusReport{
		RecipientsConfigured: len(recips),
		Recipients:           recips,
		KeyEnvSet:            strings.TrimSpace(os.Getenv("MEM_AGE_KEY")) != "",
		KeyFileEnv:           strings.TrimSpace(os.Getenv("MEM_AGE_KEY_FILE")),
		DefaultKeyFile:       defPath,
		DefaultKeyExists:     defStatErr == nil,
		IdentitiesLoaded:     len(ids),
		DecryptErrors:        []string{},
	}
	if idErr != nil {
		rep.DecryptErrors = append(rep.DecryptErrors, idErr.Error())
	}

	for _, r := range recs {
		enc := priv.IsEncrypted(r.Body)
		if r.Sensitivity == "private" || enc {
			rep.PrivateRecords++
		}
		if enc {
			rep.EncryptedRecords++
			if len(ids) > 0 {
				if _, derr := priv.Decrypt(r.Body, ids); derr != nil {
					rep.DecryptErrors = append(rep.DecryptErrors, fmt.Sprintf("%s: %v", r.ID, derr))
				} else {
					rep.DecryptOK++
				}
			}
		}
	}

	if *asJSON {
		enc := json.NewEncoder(e.Stdout)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(rep); err != nil {
			return e.fail(err)
		}
		if len(rep.DecryptErrors) > 0 {
			return ExitError
		}
		return ExitOK
	}

	fmt.Fprintf(e.Stdout, "recipients:  %d (%s)\n", rep.RecipientsConfigured, strings.Join(rep.Recipients, ", "))
	fmt.Fprintf(e.Stdout, "identities:  %d (MEM_AGE_KEY=%v, MEM_AGE_KEY_FILE=%q, default=%v)\n",
		rep.IdentitiesLoaded, rep.KeyEnvSet, rep.KeyFileEnv, rep.DefaultKeyExists)
	fmt.Fprintf(e.Stdout, "records:     %d private · %d encrypted · %d decrypt ok\n",
		rep.PrivateRecords, rep.EncryptedRecords, rep.DecryptOK)
	for _, derr := range rep.DecryptErrors {
		fmt.Fprintf(e.Stdout, "FAIL: %s\n", derr)
	}
	if len(rep.DecryptErrors) > 0 {
		return ExitError
	}
	return ExitOK
}
