// Package secrets implements "lpod secrets --json": the Podman secrets,
// without their values, with the applications whose Quadlets use them, and
// the ones Quadlets use that don't exist.
package secrets

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
)

// timeout is how long List waits for Podman.
const timeout = 30 * time.Second

// List reads the secrets and the Quadlets, with their drop-ins from dirs
// (quadlet.SearchDirs).
func List(ctx context.Context, client podman.Client, dirs []string) (contract.Secrets, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	quadlets, err := client.Quadlets(ctx)
	if err != nil {
		return contract.Secrets{}, err
	}

	secrets, err := client.Secrets(ctx)
	if err != nil {
		return contract.Secrets{}, err
	}

	return Build(secrets, quadlet.Load(quadlets, dirs)), nil
}

// Build lists secrets by name, with the applications of the .container
// units that use each one in Secret=, and the secrets they use that aren't
// among secrets.
func Build(secrets []podman.Secret, units []quadlet.Unit) contract.Secrets {
	uses := map[string][]string{}

	for _, unit := range units {
		if unit.Ext() != "container" {
			continue
		}

		// Secret= is the name, then its options after commas, such as
		// "db-password,type=env,target=DB_PASSWORD"...
		for _, value := range unit.All("Secret") {
			name, _, _ := strings.Cut(value, ",")
			if name != "" && !slices.Contains(uses[name], unit.Application()) {
				uses[name] = append(uses[name], unit.Application())
			}
		}
	}

	payload := contract.Secrets{Contract: contract.Current, Secrets: []contract.Secret{}, Missing: []contract.MissingSecret{}}
	existing := map[string]bool{}

	for _, secret := range secrets {
		existing[secret.Spec.Name] = true
		payload.Secrets = append(payload.Secrets, contract.Secret{
			Name:      secret.Spec.Name,
			Driver:    secret.Spec.Driver.Name,
			UpdatedAt: contract.ParseTime(secret.UpdatedAt),
			UsedBy:    usedBy(uses, secret.Spec.Name),
		})
	}

	slices.SortFunc(payload.Secrets, func(a, b contract.Secret) int { return cmp.Compare(a.Name, b.Name) })

	for name := range uses {
		if !existing[name] {
			payload.Missing = append(payload.Missing, contract.MissingSecret{Name: name, UsedBy: usedBy(uses, name)})
		}
	}

	slices.SortFunc(payload.Missing, func(a, b contract.MissingSecret) int { return cmp.Compare(a.Name, b.Name) })

	return payload
}

// usedBy is the applications that use the secret name, sorted.
func usedBy(uses map[string][]string, name string) []string {
	apps := slices.Clone(uses[name])
	if apps == nil {
		return []string{}
	}

	slices.Sort(apps)

	return apps
}
