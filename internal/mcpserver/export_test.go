package mcpserver

// WithBeforeWait makes wait_for_events call fn after each read that finds no event, before the wait starts.
var WithBeforeWait = withBeforeWait

// EventURIs returns the URIs of the events resources that an event matches.
var EventURIs = eventURIs
