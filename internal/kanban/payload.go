package kanban

// Limits of event payloads. A cut sets "<field>_truncated": true.
const (
	maxEventText = 1000 // characters of free text
	maxEventList = 200  // entries of an id list or an item list
)

// payload is the data of an event. It marshals to a JSON object.
type payload map[string]any

// cutText sets p[field] to v cut at maxEventText characters.
func cutText(p payload, field, v string) {
	if r := []rune(v); len(r) > maxEventText {
		v = string(r[:maxEventText])
		p[field+"_truncated"] = true
	}
	p[field] = v
}

// cutList sets p[field] to v cut at maxEventList entries. A nil v gives an empty list.
func cutList[T any](p payload, field string, v []T) {
	if v == nil {
		v = []T{}
	}
	if len(v) > maxEventList {
		v = v[:maxEventList]
		p[field+"_truncated"] = true
	}
	p[field] = v
}

// change is the {from, to} diff of one field.
func change(from, to any) payload { return payload{"from": from, "to": to} }

// textChange is the {from, to} diff of a free text field. It cuts each side like cutText.
func textChange(from, to string) payload {
	d := payload{}
	cutText(d, "from", from)
	cutText(d, "to", to)
	return d
}
