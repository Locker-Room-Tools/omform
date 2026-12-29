package operationwire

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/Locker-Room-Tools/sifilis/docs"
	"github.com/Locker-Room-Tools/sifilis/internal/application"
	"github.com/go-json-experiment/json"
	"github.com/go-json-experiment/json/jsontext"
	"github.com/google/jsonschema-go/jsonschema"
)

// Validate the complete vocabulary before deciding whether the worker supports it.
func signatureContract() *jsonschema.Resolved {
	var schema jsonschema.Schema
	if err := json.Unmarshal([]byte(docs.ChangeSignature), &schema); err != nil {
		panic(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		panic(err)
	}
	return resolved
}

var signatureSchema = signatureContract()

func ParseSignature(rawArgs []byte) (application.Rename, Receipt) {
	var args map[string]any
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return application.Rename{}, Invalid(errors.New("expected file, symbol and changes with unique keys and valid Unicode"))
	}
	for key := range args {
		if key != "file" && key != "symbol" && key != "changes" {
			return application.Rename{}, Invalid(fmt.Errorf("unexpected argument %.64q, expected file, symbol and changes", key))
		}
	}
	for _, key := range []string{"file", "symbol"} {
		if value, _ := args[key].(string); value == "" {
			return application.Rename{}, Invalid(fmt.Errorf("%s must be a nonempty string", key))
		}
	}
	if signatureSchema.Validate(args) != nil {
		return application.Rename{}, Invalid(errors.New("changes must be a nonempty array of valid edits. Use add and type, rename and to, move and a nonnegative integer position, remove, return_type, or modifiers and set"))
	}
	// Schema validation sees float64. Check the original number before narrowing.
	var raw struct {
		Changes []struct {
			Position jsontext.Value `json:"position"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(rawArgs, &raw); err != nil {
		return application.Rename{}, Invalid(err)
	}
	positions := raw.Changes
	changes := args["changes"].([]any)
	r := application.Rename{File: args["file"].(string), Symbol: args["symbol"].(string)}
	for i, raw := range changes {
		change := raw.(map[string]any)
		var edit application.SignatureEdit
		if pos, ok := change["position"].(float64); ok {
			exact, valid := new(big.Rat).SetString(string(positions[i].Position))
			if !valid || !exact.IsInt() {
				return application.Rename{}, Invalid(fmt.Errorf("changes[%d].position must be an integer", i))
			}
			if pos > 2147483647 {
				return application.Rename{}, Invalid(fmt.Errorf("changes[%d].position exceeds the supported range", i))
			}
			edit.Position = new(int(pos))
		}
		switch {
		case change["return_type"] != nil:
			edit.ReturnType = change["return_type"].(string)
		case change["modifiers"] != nil:
			edit.Modifiers = change["modifiers"].(string)
			set := []string{}
			for _, m := range change["set"].([]any) {
				set = append(set, m.(string))
			}
			edit.Set = set
		case change["add"] != nil:
			edit.Add, edit.Type = change["add"].(string), change["type"].(string)
			edit.Default, _ = change["default"].(string)
			edit.Argument, _ = change["argument"].(string)
		case change["rename"] != nil:
			edit.Rename, edit.To = change["rename"].(string), change["to"].(string)
		case change["move"] != nil:
			edit.Move = change["move"].(string)
		case change["remove"] != nil:
			edit.Remove = change["remove"].(string)
		default:
			return application.Rename{}, Receipt{"status": "failed", "reason": "unsupported", "change_index": i, "message": "Supported edits are add, rename, move, remove, return_type and modifiers."}
		}
		r.Changes = append(r.Changes, edit)
	}
	if len(r.Changes) == 1 && r.Changes[0].Rename != "" {
		r.Parameter, r.NewName = r.Changes[0].Rename, r.Changes[0].To
		r.Changes = nil
	}
	return r, nil
}

func SignatureOutcome(o application.Outcome, r application.Rename) (Receipt, error) {
	if o.Reason == "rename_conflict" {
		failure := Receipt{"status": "failed", "reason": "signature_conflict", "message": "The requested signature conflicts with the declaration, argument effects or reference bindings."}
		if len(r.Changes) <= 1 {
			failure["change_index"] = 0
		}
		attachDiagnostics(failure, o.Diagnostics)
		return failure, nil
	}
	return Outcome(o)
}
