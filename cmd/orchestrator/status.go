package main

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/domain"
	"github.com/mauriciozanettisalomao/agent-orchestrator/internal/core/port/out"
)

// status prints every slice of the plan with its state, the total cost and
// the last error of each stopped slice. It moves to BoardReader in slice 1.3.
func status(plans out.PlanReader, stateStore out.StateStorer, w io.Writer) error {
	plan, err := plans.Read()
	if err != nil {
		return err
	}
	states, err := stateStore.Load()
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tPR\tWAITING ON\tCOST\tTITLE")
	var total float64
	var problems []string
	for _, t := range plan.Tasks {
		st := states[t.ID]
		if st == nil {
			st = &domain.State{ID: t.ID, Status: domain.StatusPending}
		}
		total += st.CostUSD
		waiting := ""
		if st.Status == domain.StatusPending {
			waiting = strings.Join(plan.WaitingOn(t, states), ",")
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t$%.2f\t%s\n", t.ID, st.Status, st.PRURL, waiting, st.CostUSD, t.Title)
		if st.LastError != "" {
			problems = append(problems, fmt.Sprintf("%s: %s", t.ID, st.LastError))
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	fmt.Fprintf(w, "\nTotal agent cost: $%.2f\n", total)
	for _, p := range problems {
		fmt.Fprintf(w, "\n%s\n", p)
	}
	return nil
}
