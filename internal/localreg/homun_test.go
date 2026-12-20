package localreg

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ironpark/homun"
	"github.com/ironpark/homun/gen"
	"github.com/ironpark/homun/stateful"
)

func TestHomunValidateAndRouteInvariants(t *testing.T) {
	segGen := gen.StringFrom("abcdefghijklmnopqrstuvwxyz0123456789", 1, 8)
	repoGen := gen.SliceOf(segGen, 1, 3).Map(func(segs []string) string {
		return strings.Join(segs, "/")
	})
	tagGen := gen.StringFrom("abcdefghijklmnopqrstuvwxyz0123456789._-", 1, 16).
		Map(func(s string) string { return "v" + s })

	homun.Check(t, func(t *homun.T) {
		repo := t.Draw("repo", repoGen)
		tag := t.Draw("tag", tagGen)
		blobBytes := t.Draw("blob", gen.Bytes(0, 64))
		sum := sha256.Sum256(blobBytes)
		dgst := "sha256:" + hex.EncodeToString(sum[:])

		t.Always("valid_repo_accepted", validRepoName(repo), "repo=%q rejected", repo)
		t.Always("valid_tag_accepted", validTag(tag), "tag=%q rejected", tag)

		parsedHex, ok := parseDigest(dgst)
		t.Always("valid_digest_parsed", ok && parsedHex == hex.EncodeToString(sum[:]))

		// Traversal & uppercase repos must always be rejected.
		t.Always("dotdot_repo_rejected", !validRepoName(repo+"/../etc"))
		t.Always("upper_repo_rejected", !validRepoName(strings.ToUpper(repo)+"X"))
		t.Always("bad_digest_rejected", func() bool {
			_, ok := parseDigest("sha256:" + strings.ToUpper(hex.EncodeToString(sum[:])) + "X")
			return !ok
		}())

		// Route parsing round-trips for blobs and manifests.
		pBlob := "/v2/" + repo + "/blobs/" + dgst
		rBlob, stBlob, _, _ := parseV2Path(pBlob, pBlob)
		t.Always("blob_route_parsed", stBlob == 0 && rBlob.kind == routeBlob && rBlob.repo == repo && rBlob.digest == dgst)

		pMan := "/v2/" + repo + "/manifests/" + tag
		rMan, stMan, _, _ := parseV2Path(pMan, pMan)
		t.Always("manifest_route_parsed", stMan == 0 && rMan.kind == routeManifest && rMan.repo == repo && rMan.tag == tag && !rMan.isDigest)

		pManDig := "/v2/" + repo + "/manifests/" + dgst
		rManDig, stManDig, _, _ := parseV2Path(pManDig, pManDig)
		t.Always("manifest_digest_route_parsed", stManDig == 0 && rManDig.kind == routeManifest && rManDig.repo == repo && rManDig.isDigest && rManDig.digest == dgst)
	}, homun.WithChecks(250))
}

type regModel struct {
	blobs     map[string][]byte            // digest -> content
	manifests map[string]map[string]string // repo -> tag -> config+layer digest pair key
	tagDigest map[string]map[string]string // repo -> tag -> manifest digest
}

func newRegModel() regModel {
	return regModel{
		blobs:     map[string][]byte{},
		manifests: map[string]map[string]string{},
		tagDigest: map[string]map[string]string{},
	}
}

func cloneRegModel(m regModel) regModel {
	out := newRegModel()
	for k, v := range m.blobs {
		out.blobs[k] = slices.Clone(v)
	}
	for r, ts := range m.manifests {
		out.manifests[r] = maps.Clone(ts)
	}
	for r, ts := range m.tagDigest {
		out.tagDigest[r] = maps.Clone(ts)
	}
	return out
}

func equalRegModel(a, b regModel) bool {
	if len(a.blobs) != len(b.blobs) || len(a.tagDigest) != len(b.tagDigest) {
		return false
	}
	for k, va := range a.blobs {
		vb, ok := b.blobs[k]
		if !ok || !bytes.Equal(va, vb) {
			return false
		}
	}
	for r, ta := range a.tagDigest {
		tb, ok := b.tagDigest[r]
		if !ok || !maps.Equal(ta, tb) {
			return false
		}
	}
	return true
}

func hashRegModel(m regModel) uint64 {
	h := stateful.NewModelHasher()
	stateful.HashMap(h, m.blobs,
		func(h *stateful.ModelHasher, k string) { h.WriteString(k) },
		func(h *stateful.ModelHasher, v []byte) { h.WriteBytes(v) },
	)
	stateful.HashMap(h, m.tagDigest,
		func(h *stateful.ModelHasher, r string) { h.WriteString(r) },
		func(h *stateful.ModelHasher, ts map[string]string) {
			stateful.HashMap(h, ts,
				func(h *stateful.ModelHasher, t string) { h.WriteString(t) },
				func(h *stateful.ModelHasher, d string) { h.WriteString(d) },
			)
		},
	)
	return h.Sum64()
}

func buildTestManifest(cfgDigest string, cfgSize int, layerDigest string, layerSize int) []byte {
	doc := map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.oci.image.manifest.v1+json",
		"config": map[string]any{
			"mediaType": "application/vnd.oci.image.config.v1+json",
			"digest":    cfgDigest,
			"size":      cfgSize,
		},
		"layers": []map[string]any{
			{
				"mediaType": "application/vnd.oci.image.layer.v1.tar",
				"digest":    layerDigest,
				"size":      layerSize,
			},
		},
	}
	b, _ := json.Marshal(doc)
	return b
}

func doHTTP(h http.Handler, method, target string, body []byte, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

var errBlobSweptByGC = errors.New("blob swept by concurrent GC")

func TestHomunLocalRegStatefulLinearizable(t *testing.T) {
	repos := []string{"app/api", "app/web"}
	tags := []string{"v1", "v2", "latest"}
	payloads := [][]byte{
		[]byte(`{"architecture":"arm64","os":"linux"}`),
		[]byte("layer-data-alpha"),
		[]byte("layer-data-beta"),
	}

	type pushArgs struct {
		repo     string
		tag      string
		layerIdx int
		useChunk bool
	}
	pushGen := homun.Custom(func(s *homun.Source) pushArgs {
		return pushArgs{
			repo:     s.Draw(gen.ElementOf(repos)),
			tag:      s.Draw(gen.ElementOf(tags)),
			layerIdx: s.Draw(gen.IntRange(1, len(payloads)-1)),
			useChunk: s.Draw(gen.Bool()),
		}
	})

	uploadBlob := func(h http.Handler, repo string, data []byte, chunked bool) (string, error) {
		dgst := sha256Digest(data)
		if !chunked {
			rec := doHTTP(h, http.MethodPost, "/v2/"+repo+"/blobs/uploads/?digest="+url.QueryEscape(dgst), data, "application/octet-stream")
			if rec.Code != http.StatusCreated {
				return "", fmt.Errorf("monolithic upload %d: %s", rec.Code, rec.Body.String())
			}
			return dgst, nil
		}
		initRec := doHTTP(h, http.MethodPost, "/v2/"+repo+"/blobs/uploads/", nil, "")
		if initRec.Code != http.StatusAccepted {
			return "", fmt.Errorf("init upload %d: %s", initRec.Code, initRec.Body.String())
		}
		loc := initRec.Header().Get("Location")
		mid := len(data) / 2
		patchRec := doHTTP(h, http.MethodPatch, loc, data[:mid], "application/octet-stream")
		if patchRec.Code != http.StatusAccepted {
			return "", fmt.Errorf("patch upload %d: %s", patchRec.Code, patchRec.Body.String())
		}
		loc2 := patchRec.Header().Get("Location")
		sep := "?"
		if strings.Contains(loc2, "?") {
			sep = "&"
		}
		putRec := doHTTP(h, http.MethodPut, loc2+sep+"digest="+url.QueryEscape(dgst), data[mid:], "application/octet-stream")
		if putRec.Code != http.StatusCreated {
			return "", fmt.Errorf("put upload %d: %s", putRec.Code, putRec.Body.String())
		}
		return dgst, nil
	}

	makePushRule := func(allowConcurrentGCAbsent bool) stateful.ActionSpec[*Server, regModel] {
		return stateful.StaticRuleErr("PushImage", 5, pushGen,
			func(srv *Server, a pushArgs) (string, error) {
				h := srv.Handler()
				cfgData := payloads[0]
				layerData := payloads[a.layerIdx]
				cfgDgst, err := uploadBlob(h, a.repo, cfgData, false)
				if err != nil {
					return "", err
				}
				layerDgst, err := uploadBlob(h, a.repo, layerData, a.useChunk)
				if err != nil {
					return "", err
				}
				man := buildTestManifest(cfgDgst, len(cfgData), layerDgst, len(layerData))
				rec := doHTTP(h, http.MethodPut, "/v2/"+a.repo+"/manifests/"+a.tag, man, "application/vnd.oci.image.manifest.v1+json")
				if rec.Code == http.StatusBadRequest && strings.Contains(rec.Body.String(), "BLOB_UNKNOWN") {
					return "", fmt.Errorf("%w: %s", errBlobSweptByGC, rec.Body.String())
				}
				if rec.Code != http.StatusCreated {
					return "", fmt.Errorf("put manifest %d: %s", rec.Code, rec.Body.String())
				}
				return rec.Header().Get("Docker-Content-Digest"), nil
			},
			func(m *regModel, a pushArgs, gotDigest string, err error) error {
				if allowConcurrentGCAbsent && errors.Is(err, errBlobSweptByGC) {
					// Per localreg's documented contract (see TestConcurrentPushGCListRace),
					// concurrent GC/DeleteTag may reclaim unreferenced blobs between blob PUT
					// and manifest PUT, leaving all existing tags unchanged.
					return nil
				}
				if err != nil {
					return fmt.Errorf("PushImage(%s:%s): %v", a.repo, a.tag, err)
				}
				cfgData := payloads[0]
				layerData := payloads[a.layerIdx]
				cfgDgst := sha256Digest(cfgData)
				layerDgst := sha256Digest(layerData)
				man := buildTestManifest(cfgDgst, len(cfgData), layerDgst, len(layerData))
				wantDigest := sha256Digest(man)
				if gotDigest != wantDigest {
					return fmt.Errorf("manifest digest=%q, want %q", gotDigest, wantDigest)
				}
				m.blobs[cfgDgst] = cfgData
				m.blobs[layerDgst] = layerData
				if m.tagDigest[a.repo] == nil {
					m.tagDigest[a.repo] = map[string]string{}
				}
				m.tagDigest[a.repo][a.tag] = wantDigest
				if m.manifests[a.repo] == nil {
					m.manifests[a.repo] = map[string]string{}
				}
				m.manifests[a.repo][a.tag] = layerDgst
				return nil
			},
		)
	}
	pushRuleSeq := makePushRule(false)
	pushRuleParallel := makePushRule(true)

	type tagRef struct {
		repo string
		tag  string
	}
	tagRefGen := homun.Custom(func(s *homun.Source) tagRef {
		return tagRef{
			repo: s.Draw(gen.ElementOf(repos)),
			tag:  s.Draw(gen.ElementOf(tags)),
		}
	})

	getManifestRule := stateful.StaticRule("GetManifest", 4, tagRefGen,
		func(srv *Server, a tagRef) struct {
			code   int
			digest string
		} {
			rec := doHTTP(srv.Handler(), http.MethodGet, "/v2/"+a.repo+"/manifests/"+a.tag, nil, "")
			return struct {
				code   int
				digest string
			}{rec.Code, rec.Header().Get("Docker-Content-Digest")}
		},
		func(m *regModel, a tagRef, got struct {
			code   int
			digest string
		}) error {
			wantDgst, exists := m.tagDigest[a.repo][a.tag]
			if !exists {
				if got.code != http.StatusNotFound {
					return fmt.Errorf("GET missing %s:%s status=%d, want 404", a.repo, a.tag, got.code)
				}
				return nil
			}
			if got.code != http.StatusOK || got.digest != wantDgst {
				return fmt.Errorf("GET %s:%s = (%d,%q), want (200,%q)", a.repo, a.tag, got.code, got.digest, wantDgst)
			}
			return nil
		},
	)

	deleteTagRule := stateful.StaticRuleErr("DeleteTag", 3, tagRefGen,
		func(srv *Server, a tagRef) (GCResult, error) {
			return srv.DeleteTag(a.repo, a.tag)
		},
		func(m *regModel, a tagRef, _ GCResult, err error) error {
			_, exists := m.tagDigest[a.repo][a.tag]
			if !exists {
				if !errors.Is(err, fs.ErrNotExist) {
					return fmt.Errorf("DeleteTag missing %s:%s err=%v, want ErrNotExist", a.repo, a.tag, err)
				}
				return nil
			}
			if err != nil {
				return fmt.Errorf("DeleteTag(%s:%s): %v", a.repo, a.tag, err)
			}
			delete(m.tagDigest[a.repo], a.tag)
			delete(m.manifests[a.repo], a.tag)
			if len(m.tagDigest[a.repo]) == 0 {
				delete(m.tagDigest, a.repo)
			}
			return nil
		},
	)

	listRule := stateful.NoArgRuleErr("List", 3,
		func(srv *Server) ([]ImageEntry, error) { return srv.List() },
		func(m *regModel, got []ImageEntry, err error) error {
			if err != nil {
				return fmt.Errorf("List: %v", err)
			}
			want := map[string]string{}
			for repo, ts := range m.tagDigest {
				for tag, dgst := range ts {
					want[repo+":"+tag] = dgst
				}
			}
			if len(got) != len(want) {
				return fmt.Errorf("List count=%d, want %d", len(got), len(want))
			}
			for _, e := range got {
				if want[e.Repository+":"+e.Tag] != e.Digest {
					return fmt.Errorf("List entry %s:%s digest=%q, want %q", e.Repository, e.Tag, e.Digest, want[e.Repository+":"+e.Tag])
				}
			}
			return nil
		},
	)

	gcRule := stateful.NoArgRuleErr("GC", 2,
		func(srv *Server) (GCResult, error) { return srv.GC() },
		func(_ *regModel, _ GCResult, err error) error {
			if err != nil {
				return fmt.Errorf("GC: %v", err)
			}
			return nil
		},
	)

	stateful.Run(t, stateful.Config[*Server, regModel]{
		Init: func(t *homun.T) (*Server, regModel) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "uploads"), 0o700); err != nil {
				panic(err)
			}
			return New(Config{Dir: dir}), newRegModel()
		},
		Actions: []stateful.ActionSpec[*Server, regModel]{
			pushRuleSeq, getManifestRule, deleteTagRule, listRule, gcRule,
		},
		CheckInvariant: func(srv *Server, m regModel) error {
			// Every tagged manifest's blobs must remain readable even after GC!
			for repo, ts := range m.manifests {
				for tag, layerDgst := range ts {
					rec := doHTTP(srv.Handler(), http.MethodHead, "/v2/"+repo+"/blobs/"+layerDgst, nil, "")
					if rec.Code != http.StatusOK {
						return fmt.Errorf("live blob %s for %s:%s missing (HTTP %d)", layerDgst, repo, tag, rec.Code)
					}
				}
			}
			return nil
		},
	}, homun.WithChecks(50))

	// Concurrent push/get/list/delete/GC linearizability check (verifies race-freedom and final consistency).
	stateful.RunParallel(t, stateful.ParallelConfig[*Server, regModel]{
		Config: stateful.Config[*Server, regModel]{
			Init: func(t *homun.T) (*Server, regModel) {
				dir := t.TempDir()
				if err := os.MkdirAll(filepath.Join(dir, "uploads"), 0o700); err != nil {
					panic(err)
				}
				return New(Config{Dir: dir}), newRegModel()
			},
			Actions: []stateful.ActionSpec[*Server, regModel]{
				pushRuleParallel, getManifestRule, deleteTagRule, listRule, gcRule,
			},
		},
		Workers:          3,
		MaxPrefixSteps:   3,
		MaxParallelSteps: 3,
		ParallelRetries:  2,
		CloneModel:       cloneRegModel,
		EqualModel:       equalRegModel,
		HashModel:        hashRegModel,
		FinalSnapshot: func(srv *Server) func(regModel) error {
			entries, lerr := srv.List()
			_, gcErr := srv.GC()
			sweepErr := srv.sweepStaleFiles()
			return func(finalM regModel) error {
				if lerr != nil || gcErr != nil || sweepErr != nil {
					return fmt.Errorf("final ops failed: list=%v gc=%v sweep=%v", lerr, gcErr, sweepErr)
				}
				want := map[string]string{}
				for repo, ts := range finalM.tagDigest {
					for tag, dgst := range ts {
						want[repo+":"+tag] = dgst
					}
				}
				if len(entries) != len(want) {
					return fmt.Errorf("final List=%d, want %d", len(entries), len(want))
				}
				for _, e := range entries {
					if want[e.Repository+":"+e.Tag] != e.Digest {
						return fmt.Errorf("final %s:%s digest=%q, want %q", e.Repository, e.Tag, e.Digest, want[e.Repository+":"+e.Tag])
					}
				}
				return nil
			}
		},
	}, homun.WithChecks(25), homun.WithPropID("localreg_parallel_linearizable"))
}
