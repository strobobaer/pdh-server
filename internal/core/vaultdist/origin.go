package vaultdist

// Herkunftsnachweis: GitHub hält zu jedem Image-Digest signierte Bau-Nachweise (SLSA) bereit. Geprüft wird mit
// sigstore-go gegen die öffentliche Vertrauenswurzel von Sigstore: Zertifikatskette, Eintrag im öffentlichen
// Protokoll (Rekor), Zeitpunkt, Unterschrift – und dann genau der Aussteller, der Arbeitsablauf und das Versions-Tag.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/sigstore/sigstore-go/pkg/bundle"
	"github.com/sigstore/sigstore-go/pkg/fulcio/certificate"
	"github.com/sigstore/sigstore-go/pkg/root"
	"github.com/sigstore/sigstore-go/pkg/tuf"
	"github.com/sigstore/sigstore-go/pkg/verify"
)

const (
	githubIssuer = "https://token.actions.githubusercontent.com"
	slsaV1       = "https://slsa.dev/provenance/v1"
)

// TrustFunc liefert die Vertrauenswurzel.
type TrustFunc func(ctx context.Context) (root.TrustedMaterial, error)

// SigstoreTrust holt die aktuelle Vertrauenswurzel über TUF; der Anker steckt in der Bibliothek. cacheDir hält den
// letzten Stand fest, damit niemand einen älteren unterschieben kann.
func SigstoreTrust(cacheDir string) TrustFunc {
	return func(ctx context.Context) (root.TrustedMaterial, error) {
		type res struct {
			t   *root.TrustedRoot
			err error
		}
		ch := make(chan res, 1)
		go func() {
			o := tuf.DefaultOptions()
			o.CachePath = cacheDir
			t, err := root.FetchTrustedRootWithOptions(o)
			ch <- res{t, err}
		}()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case r := <-ch:
			if r.err != nil {
				return nil, r.err
			}
			return r.t, nil
		}
	}
}

func (s *Source) verifyOrigin(ctx context.Context, version, digest string) error {
	if s.Trust == nil {
		return errors.New("keine Vertrauenswurzel")
	}
	b, err := s.getBytes(ctx, s.github()+"/repos/"+Repo+"/attestations/"+digest, map[string]string{"Accept": "application/vnd.github+json"}, 8<<20)
	if err != nil {
		return err
	}
	tm, err := s.Trust(ctx)
	if err != nil {
		return fmt.Errorf("Vertrauenswurzel von Sigstore nicht abrufbar: %w", err)
	}
	return VerifyAttestations(b, version, digest, tm)
}

// VerifyAttestations: Mindestens ein Nachweis muss vollständig passen. Antwort von GitHub als JSON.
func VerifyAttestations(raw []byte, version, digest string, tm root.TrustedMaterial) error {
	if !ValidVersion(version) || !digestRe.MatchString(digest) {
		return errors.New("ungültige Angaben")
	}
	var list struct {
		Attestations []struct {
			Bundle json.RawMessage `json:"bundle"`
		} `json:"attestations"`
	}
	if json.Unmarshal(raw, &list) != nil || len(list.Attestations) == 0 {
		return errors.New("zu diesem Image gibt es keinen Nachweis")
	}
	sum, _ := hex.DecodeString(strings.TrimPrefix(digest, "sha256:"))
	workflow := sourceURI + "/.github/workflows/release.yml@refs/tags/" + version
	san, err := verify.NewSANMatcher(workflow, "")
	if err != nil {
		return err
	}
	iss, err := verify.NewIssuerMatcher(githubIssuer, "")
	if err != nil {
		return err
	}
	id, err := verify.NewCertificateIdentity(san, iss, certificate.Extensions{
		RunnerEnvironment:   "github-hosted",
		SourceRepositoryURI: sourceURI,
		SourceRepositoryRef: "refs/tags/" + version,
		BuildConfigURI:      workflow,
	})
	if err != nil {
		return err
	}
	v, err := verify.NewVerifier(tm, verify.WithSignedCertificateTimestamps(1), verify.WithTransparencyLog(1), verify.WithObserverTimestamps(1))
	if err != nil {
		return err
	}
	policy := verify.NewPolicy(verify.WithArtifactDigest("sha256", sum), verify.WithCertificateIdentity(id))
	var last error
	for i, a := range list.Attestations {
		if i >= 30 {
			break
		}
		var bd bundle.Bundle
		if err := bd.UnmarshalJSON(a.Bundle); err != nil {
			last = errors.New("der Nachweis ist nicht lesbar")
			continue
		}
		res, err := v.Verify(&bd, policy)
		if err != nil {
			last = err
			continue
		}
		if res.Statement == nil || res.Statement.PredicateType != slsaV1 {
			last = errors.New("der Nachweis ist kein Bau-Nachweis")
			continue
		}
		return nil
	}
	return fmt.Errorf("kein Nachweis passt zu Version %s (%w)", version, last)
}
