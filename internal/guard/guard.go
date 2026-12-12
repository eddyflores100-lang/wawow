// Package guard enforces wawow's read-only rule on the source tree.
//
// It parses every Go file and fails if any code could make WhatsApp send
// something visible to another person. Exactly two outbound calls are allowed,
// both in internal/wa:
//
//   - SendPresence, only inside SetPresenceUnavailable, only with
//     types.PresenceUnavailable;
//   - SendMessage, only inside RequestOlderHistory, exactly once, addressed to
//     c.cli.Store.ID.ToNonAD() with whatsmeow.SendRequestExtra{Peer: true}.
package guard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
)

// Forbidden whatsmeow identifiers: anything that sends, marks, reacts,
// mutates groups/profile/privacy, uploads, or exposes raw internals.
var Forbidden = map[string]bool{
	"MarkRead": true, "SendChatPresence": true, "BuildReaction": true, "SendReaction": true,
	"RevokeMessage": true, "BuildRevoke": true, "BuildEdit": true, "BuildPollCreation": true,
	"BuildPollVote": true, "BuildMessageKey": true, "BuildUnavailableMessageRequest": true,
	"CreateGroup": true, "UpdateGroupParticipants": true, "UpdateGroupRequestParticipants": true,
	"SetGroupName": true, "SetGroupTopic": true, "SetGroupPhoto": true, "SetGroupDescription": true,
	"SetGroupAnnounce": true, "SetGroupLocked": true, "SetGroupJoinApprovalMode": true,
	"SetGroupMemberAddMode": true, "LeaveGroup": true, "JoinGroupWithLink": true,
	"JoinGroupWithInvite": true, "GetGroupInviteLink": true, "LinkGroup": true, "UnlinkGroup": true,
	"SetStatusMessage": true, "SetPrivacySetting": true, "SetDefaultDisappearingTimer": true,
	"SetDisappearingTimer": true, "SendAppState": true, "UploadMedia": true, "Upload": true,
	"UploadReader": true, "UploadNewsletter": true, "UploadNewsletterReader": true,
	"SendFBMessage": true, "SendMediaRetryReceipt": true, "RejectCall": true,
	"UpdateBlocklist": true, "CreateNewsletter": true, "FollowNewsletter": true,
	"UnfollowNewsletter": true, "NewsletterMarkViewed": true, "NewsletterSendReaction": true,
	"NewsletterToggleMute": true, "NewsletterSubscribeLiveUpdates": true, "SetPassive": true,
	"DangerousInternals": true, "SendPeerMessage": true, "SetForceActiveDeliveryReceipts": true,
	"PairPhone": true, "SendProtocolMessageReceipt": true, "StoreLIDPNMapping": true,
}

type Violation struct {
	Pos string
	Msg string
}

func (v Violation) String() string { return v.Pos + ": " + v.Msg }

const waRoot = "go.mau.fi/whatsmeow"

// Check scans every .go file under root (skipping testdata and vendor).
func Check(root string) ([]Violation, error) {
	files := map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == "testdata" || name == "vendor" || (strings.HasPrefix(name, ".") && p != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".go") {
			rel, _ := filepath.Rel(root, p)
			files[filepath.ToSlash(rel)] = nil
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return CheckFiles(root, files)
}

// CheckFiles checks the given files (relative path → source; nil source means
// read from root/path). Exposed so tests can feed synthetic sources.
func CheckFiles(root string, files map[string][]byte) ([]Violation, error) {
	fset := token.NewFileSet()
	var vs []Violation
	sendSites := 0
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, rel := range names {
		var src any
		if files[rel] != nil {
			src = files[rel]
		}
		f, err := parser.ParseFile(fset, filepath.Join(root, rel), src, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		inWA := strings.HasPrefix(rel, "internal/wa/")
		isTest := strings.HasSuffix(rel, "_test.go")
		isGuard := strings.HasPrefix(rel, "internal/guard/")

		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == waRoot && !inWA {
				vs = append(vs, Violation{fset.Position(imp.Pos()).String(), "only internal/wa may import " + waRoot})
			}
			if path == "unsafe" && !isGuard {
				vs = append(vs, Violation{fset.Position(imp.Pos()).String(), "unsafe is not allowed"})
			}
		}
		if isGuard {
			continue // the guard's own forbidden-name table is not a call
		}
		if strings.HasPrefix(rel, "internal/mcp/") {
			for _, imp := range f.Imports {
				p := strings.Trim(imp.Path.Value, `"`)
				if strings.HasPrefix(p, "go.mau.fi/") || strings.HasSuffix(p, "/internal/wa") || strings.HasSuffix(p, "/internal/ingest") || strings.HasSuffix(p, "/internal/daemon") {
					vs = append(vs, Violation{fset.Position(imp.Pos()).String(), "internal/mcp may not import " + p})
				}
			}
		}

		// Walk with knowledge of the enclosing function.
		for _, decl := range f.Decls {
			fn, _ := decl.(*ast.FuncDecl)
			funcName := ""
			if fn != nil {
				funcName = fn.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.SelectorExpr:
					name := x.Sel.Name
					pos := fset.Position(x.Pos()).String()
					if Forbidden[name] {
						vs = append(vs, Violation{pos, "forbidden whatsmeow call " + name})
					}
					if strings.HasPrefix(rel, "internal/mcp/") && !isTest && name == "OpenWriter" {
						vs = append(vs, Violation{pos, "internal/mcp must use store.Reader, not OpenWriter"})
					}
					if name == "SendPresence" && !(inWA && !isTest && funcName == "SetPresenceUnavailable") {
						vs = append(vs, Violation{pos, "SendPresence is only allowed inside wa.SetPresenceUnavailable"})
					}
					if name == "SendMessage" && !(inWA && !isTest && funcName == "RequestOlderHistory") {
						vs = append(vs, Violation{pos, "SendMessage is only allowed inside wa.RequestOlderHistory"})
					}
				case *ast.CallExpr:
					sel, ok := x.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					pos := fset.Position(x.Pos()).String()
					switch sel.Sel.Name {
					case "SendPresence":
						if inWA && funcName == "SetPresenceUnavailable" {
							if len(x.Args) != 2 || expr(fset, x.Args[1]) != "types.PresenceUnavailable" {
								vs = append(vs, Violation{pos, "SendPresence must be called with (ctx, types.PresenceUnavailable)"})
							}
						}
					case "SendMessage":
						if inWA && funcName == "RequestOlderHistory" {
							sendSites++
							if len(x.Args) != 4 {
								vs = append(vs, Violation{pos, "SendMessage must be (ctx, own JID, msg, SendRequestExtra{Peer: true})"})
								break
							}
							if got := expr(fset, x.Args[1]); got != "c.cli.Store.ID.ToNonAD()" {
								vs = append(vs, Violation{pos, "SendMessage recipient must be c.cli.Store.ID.ToNonAD(), got " + got})
							}
							if got := expr(fset, x.Args[3]); got != "whatsmeow.SendRequestExtra{Peer: true}" {
								vs = append(vs, Violation{pos, "SendMessage extra must be whatsmeow.SendRequestExtra{Peer: true}, got " + got})
							}
						}
					}
				}
				return true
			})
		}
	}
	if sendSites > 1 {
		vs = append(vs, Violation{"internal/wa", fmt.Sprintf("found %d SendMessage call sites; exactly one is allowed", sendSites)})
	}
	return vs, nil
}

func expr(fset *token.FileSet, e ast.Expr) string {
	var b strings.Builder
	_ = printer.Fprint(&b, fset, e)
	return b.String()
}
