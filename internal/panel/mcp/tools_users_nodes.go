//go:build !js

package mcp

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"connectrpc.com/connect"

	adminv1 "github.com/mistgate/mistgate/gen/mistgate/admin/v1"
	"github.com/mistgate/mistgate/gen/mistgate/admin/v1/adminv1connect"
)

// users_nodes_set: the node choice of many people at once. A person gets a node when a group of theirs gives it AND (they use all
// nodes OR it is in their own list); this tool works on the second half, and the plan says per person what they really gain and lose
// once the groups' own exclusions are counted.

const (
	maxUsersNodesPeople = 500      // the panel's limit for one SetUsersNodes call
	maxUsersNodesLines  = 25       // people (and skipped people) a plan names one by one
	usersNodesPageSize  = 200      // the panel's largest ListUsers page
	maxUsersNodesArgs   = 32 << 10 // 500 resolved ids do not fit the usual 8 KiB of arguments
)

type usersNodesSetArgs struct {
	ReasonField
	UserIDs       []string `json:"user_ids,omitempty" jsonschema:"1 to 50 user ids; give this or group_id"`
	GroupID       string   `json:"group_id,omitempty" jsonschema:"every person who has this group as their main or an extra group (at most 500 people); give this or user_ids"`
	All           bool     `json:"all,omitempty" jsonschema:"true: the person uses all nodes (the nodes their groups give, new ones too); their own list is kept, so switching all off later gives it back"`
	AddNodeIDs    []string `json:"add_node_ids,omitempty" jsonschema:"nodes (id or exact name) to put into the own list of every person who does not use all nodes"`
	RemoveNodeIDs []string `json:"remove_node_ids,omitempty" jsonschema:"nodes (id or exact name) to take out of the own list of every person who does not use all nodes"`
}

// usersNodesChange is what the call does for one person.
type usersNodesChange struct {
	name                 string
	gain, lose, notGiven []string // node names: really gained, really lost, put into / taken out of the list without effect (their groups do not give it)
	skip                 string   // "" = changed; all_nodes or unchanged
}

func (ch usersNodesChange) line() string {
	var parts []string
	for _, p := range []struct {
		label string
		names []string
	}{{"gets", ch.gain}, {"loses", ch.lose}, {"not given by their groups", ch.notGiven}} {
		if len(p.names) > 0 {
			parts = append(parts, p.label+" "+strings.Join(p.names, ", "))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "gets nothing new now (the list is kept for later)")
	}
	return nm(ch.name) + ": " + strings.Join(parts, "; ")
}

// usersOf resolves the people of a plan: the named ones, or everybody of a group (main or extra), at most maxUsersNodesPeople.
func (c *call) usersOf(a usersNodesSetArgs) ([]*adminv1.User, error) {
	if (len(a.UserIDs) > 0) == (a.GroupID != "") {
		return nil, errors.New("give user_ids or group_id, one of the two")
	}
	if a.GroupID == "" {
		ids, err := uniqueIDs("user_ids", a.UserIDs, false)
		if err != nil {
			return nil, err
		}
		out := make([]*adminv1.User, 0, len(ids))
		for _, id := range ids {
			r, err := c.getUser(id)
			if err != nil {
				return nil, err
			}
			out = append(out, r.GetUser())
		}
		return out, nil
	}
	if _, err := c.groupByID(a.GroupID); err != nil {
		return nil, err
	}
	var out []*adminv1.User
	for offset := uint32(0); ; offset += usersNodesPageSize {
		r, err := c.cl.User.ListUsers(c.ctx, connect.NewRequest(&adminv1.ListUsersRequest{GroupId: a.GroupID, PageSize: usersNodesPageSize, Offset: offset}))
		if err != nil {
			return nil, apiError(err)
		}
		out = append(out, r.Msg.GetUsers()...)
		if len(out) > maxUsersNodesPeople {
			return nil, fmt.Errorf("the group has more than %d people: name them with user_ids in several plans", maxUsersNodesPeople)
		}
		if len(r.Msg.GetUsers()) < usersNodesPageSize {
			break
		}
	}
	if len(out) == 0 {
		return nil, errors.New("nobody is in this group")
	}
	return out, nil
}

// nodeIDsOf resolves nodes by id or exact name against the listed nodes. A retired node is refused where it would be put into a list.
func nodeIDsOf(what string, refs []string, nodes []*adminv1.Node, forAdd bool) ([]string, error) {
	if len(refs) > maxIDs {
		return nil, fmt.Errorf("%s: at most %d nodes", what, maxIDs)
	}
	var out []string
	for _, ref := range refs {
		n, err := resolveNode(nodes, ref)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		if forAdd && n.GetStatus() == adminv1.NodeStatus_NODE_STATUS_RETIRED {
			return nil, fmt.Errorf("%s: node %s is retired", what, nm(n.GetName()))
		}
		if !slices.Contains(out, n.GetId()) {
			out = append(out, n.GetId())
		}
	}
	return out, nil
}

// perNode counts people per node name as "de1: 17 people, nl1: 3 people" in the order of the nodes given.
func perNode(order []string, count map[string]int) string {
	var parts []string
	for _, name := range order {
		if n := count[name]; n > 0 {
			parts = append(parts, nm(name)+": "+plural(n, "person", "people"))
		}
	}
	return strings.Join(parts, ", ")
}

var usersNodesSet = changeSpec[usersNodesSetArgs]{
	name: "users_nodes_set", min: ProfileOperator, maxArgs: maxUsersNodesArgs,
	procs: procs(adminv1connect.UserServiceGetUserProcedure, adminv1connect.UserServiceListUsersProcedure, adminv1connect.UserServiceSetUsersNodesProcedure,
		adminv1connect.GroupServiceListGroupsProcedure, adminv1connect.NodeServiceListNodesProcedure),
	desc: "Choose nodes for many people at once, by user_ids (up to 50) or group_id (everyone who has the group, up to 500) and exactly one of: all (they use all nodes: the nodes their groups give, new ones too; " +
		"their own list is kept), add_node_ids (put the nodes into the own list of the people who do not use all nodes) or remove_node_ids. Nodes are ids or exact names. " +
		"A person gets a node only when a group of theirs gives it AND (they use all nodes OR it is in their own list): this tool changes the second half. The plan lists, per person, the nodes they really gain and lose " +
		"(a node their groups do not give is shown as not given by their groups, never as a gain) and the people it skips with the reason (all_nodes: they use all nodes already; unchanged). " +
		"Use it when node_get shows people_held_by_list for a node that is shared to groups. " + tokenUserChangeDescription,
	plan: func(c *call, a usersNodesSetArgs) (*planned, error) {
		asks := 0
		for _, on := range []bool{a.All, len(a.AddNodeIDs) > 0, len(a.RemoveNodeIDs) > 0} {
			if on {
				asks++
			}
		}
		if asks != 1 {
			return nil, errors.New("give exactly one of all, add_node_ids and remove_node_ids")
		}
		users, err := c.usersOf(a)
		if err != nil {
			return nil, err
		}
		nodes, err := c.listNodes()
		if err != nil {
			return nil, err
		}
		add, err := nodeIDsOf("add_node_ids", a.AddNodeIDs, nodes, true)
		if err != nil {
			return nil, err
		}
		remove, err := nodeIDsOf("remove_node_ids", a.RemoveNodeIDs, nodes, false)
		if err != nil {
			return nil, err
		}
		groups, err := c.groups()
		if err != nil {
			return nil, err
		}
		disabled := map[string][]string{}
		for _, g := range groups {
			disabled[g.GetId()] = g.GetDisabledNodeIds()
		}
		names := map[string]string{}
		var live []string // the nodes a group can hand out, by id, in the list's order
		for _, n := range nodes {
			names[n.GetId()] = n.GetName()
			if n.GetStatus() != adminv1.NodeStatus_NODE_STATUS_RETIRED {
				live = append(live, n.GetId())
			}
		}
		var changes []usersNodesChange
		for _, u := range users {
			gives := func(node string) bool { // some group of the person hands the node out
				for _, gid := range append([]string{u.GetGroupId()}, u.GetExtraGroupIds()...) {
					if d, ok := disabled[gid]; ok && !slices.Contains(d, node) {
						return true
					}
				}
				return false
			}
			own := u.GetNodes().GetNodeIds()
			ch := usersNodesChange{name: u.GetName()}
			name := func(id string) string { return valueOrDefault(names[id], id) }
			switch {
			case a.All && u.GetNodes().GetAll():
				ch.skip = "unchanged"
			case a.All:
				for _, id := range live {
					if gives(id) && !slices.Contains(own, id) {
						ch.gain = append(ch.gain, name(id))
					}
				}
			case u.GetNodes().GetAll():
				ch.skip = "all_nodes"
			case len(add) > 0:
				touched := false
				for _, id := range add {
					if slices.Contains(own, id) {
						continue
					}
					touched = true
					if gives(id) {
						ch.gain = append(ch.gain, name(id))
					} else {
						ch.notGiven = append(ch.notGiven, name(id))
					}
				}
				if !touched {
					ch.skip = "unchanged"
				}
			default:
				touched := false
				for _, id := range remove {
					if !slices.Contains(own, id) {
						continue
					}
					touched = true
					if gives(id) {
						ch.lose = append(ch.lose, name(id))
					} else {
						ch.notGiven = append(ch.notGiven, name(id))
					}
				}
				switch {
				case !touched:
					ch.skip = "unchanged"
				case !slices.ContainsFunc(own, func(id string) bool { return !slices.Contains(remove, id) }):
					ch.skip, ch.lose, ch.notGiven = "last_node", nil, nil // the list would be empty: the panel leaves this person alone
				}
			}
			changes = append(changes, ch)
		}

		var facts []Fact
		var changedLines, skippedLines []string
		gained, lost, notGiven := map[string]int{}, map[string]int{}, map[string]int{}
		var order []string
		for _, ch := range changes {
			for _, n := range slices.Concat(ch.gain, ch.lose, ch.notGiven) {
				if !slices.Contains(order, n) {
					order = append(order, n)
				}
			}
			if ch.skip != "" {
				skippedLines = append(skippedLines, nm(ch.name)+": "+ch.skip)
				continue
			}
			changedLines = append(changedLines, ch.line())
			for _, n := range ch.gain {
				gained[n]++
			}
			for _, n := range ch.lose {
				lost[n]++
			}
			for _, n := range ch.notGiven {
				notGiven[n]++
			}
		}
		changed := len(changes) - len(skippedLines)
		ids := make([]string, len(users))
		for i, u := range users {
			ids[i] = u.GetId()
		}
		var what string
		switch {
		case a.All:
			what = "all nodes their groups give (the own list is kept)"
		case len(add) > 0:
			what = "add to the own list: " + namesOfIDs(add, names)
		default:
			what = "take out of the own list: " + namesOfIDs(remove, names)
		}
		facts = append(facts, Fact{Key: "count", Value: strconv.Itoa(len(users))}, Fact{Key: "nodes", Value: what, Untrusted: true})
		for i, line := range changedLines {
			if i == maxUsersNodesLines {
				facts = append(facts, Fact{Key: "users", Value: "and " + plural(len(changedLines)-i, "more person", "more people")})
				break
			}
			facts = append(facts, Fact{Key: "users", Value: line, Untrusted: true})
		}
		if v := perNode(order, gained); v != "" {
			facts = append(facts, Fact{Key: "nodes_gained", Value: v, Untrusted: true})
		}
		if v := perNode(order, lost); v != "" {
			facts = append(facts, Fact{Key: "nodes_lost", Value: v, Untrusted: true})
		}
		if v := perNode(order, notGiven); v != "" {
			facts = append(facts, Fact{Key: "nodes_not_given", Value: v, Untrusted: true})
		}
		for i, line := range skippedLines {
			if i == maxUsersNodesLines {
				facts = append(facts, Fact{Key: "users_skipped", Value: "and " + plural(len(skippedLines)-i, "more person", "more people")})
				break
			}
			facts = append(facts, Fact{Key: "users_skipped", Value: line, Untrusted: true})
		}
		if changed == 0 {
			return nil, errors.New("nothing to change: every person is skipped (they use all nodes already, or have what was asked)")
		}
		danger, budgetFacts, err := c.userChangeBudget(changed)
		if err != nil {
			return nil, err
		}
		facts = append(facts, budgetFacts...)
		stored := usersNodesSetArgs{UserIDs: ids, All: a.All, AddNodeIDs: add, RemoveNodeIDs: remove}
		return &planned{
			Summary: fmt.Sprintf("Change the node choice of %s (%d skipped).", plural(changed, "person", "people"), len(skippedLines)),
			Facts:   facts, Danger: danger, Params: stored,
		}, nil
	},
	apply: func(c *call, a usersNodesSetArgs, _ Plan) (done, error) {
		r, err := c.cl.User.SetUsersNodes(c.ctx, connect.NewRequest(&adminv1.SetUsersNodesRequest{
			UserIds: a.UserIDs, All: a.All, AddNodeIds: a.AddNodeIDs, RemoveNodeIds: a.RemoveNodeIDs,
		}))
		if err != nil {
			return done{}, apiError(err)
		}
		changed := len(r.Msg.GetUsers()) - len(r.Msg.GetSkipped())
		return doneWith("users_nodes_set", "The node choice of "+plural(changed, "person", "people")+" was updated ("+strconv.Itoa(len(r.Msg.GetSkipped()))+" skipped).",
			"n", strconv.Itoa(changed), "skipped", strconv.Itoa(len(r.Msg.GetSkipped()))), nil
	},
}

// namesOfIDs words node ids as their names.
func namesOfIDs(ids []string, names map[string]string) string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = nm(valueOrDefault(names[id], id))
	}
	return strings.Join(out, ", ")
}
