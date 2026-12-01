package main

import (
	"fmt"
	"sort"

	pb "github.com/siderolabs/discovery-api/api/v1alpha1/server/pb"
)

// tableLines renders the who-table: ID / DATA / ENDPOINTS.
// The ID column is sized to the longest ID: Talos affiliate IDs are ~44
// chars, so any fixed width shorter than that shifts the numeric columns.
func tableLines(affiliates []*pb.Affiliate) []string {
	sorted := sortByID(affiliates)

	idw := len("ID")
	for _, a := range sorted {
		if l := len(a.GetId()); l > idw {
			idw = l
		}
	}

	lines := make([]string, 0, len(sorted)+2)
	lines = append(lines, fmt.Sprintf("%-*s %10s %10s", idw, "ID", "DATA", "ENDPOINTS"))
	for _, a := range sorted {
		lines = append(lines, fmt.Sprintf("%-*s %10d %10d", idw, a.GetId(), len(a.GetData()), len(a.GetEndpoints())))
	}
	return lines
}

// decodedTableLines renders the who-table with payloads decrypted:
// ID / TYPE / OS / HOSTNAME / ADDRESSES / ENDPOINTS. Undecodable payloads
// are marked, never dropped.
func decodedTableLines(affiliates []*pb.Affiliate, dec *decoder) []string {
	sorted := sortByID(affiliates)

	type row struct{ id, mtype, os, hostname, addrs, eps string }
	rows := make([]row, 0, len(sorted))
	for _, a := range sorted {
		r := row{id: a.GetId(), addrs: "-", eps: "-"}
		if aff, err := dec.affiliateData(a.GetData()); err == nil {
			r.mtype = orDash(aff.GetMachineType())
			r.os = orDash(aff.GetOperatingSystem())
			r.hostname = orDash(aff.GetHostname())
			if ips := formatIPs(aff.GetAddresses()); ips != "" {
				r.addrs = ips
			}
		} else {
			r.mtype, r.os, r.hostname, r.addrs = "!", "!", "!", "!"
		}
		if eps, err := dec.endpoints(a.GetEndpoints()); err == nil && len(eps) > 0 {
			r.eps = formatEndpoints(eps)
		}
		rows = append(rows, r)
	}

	widths := [6]int{len("ID"), len("TYPE"), len("OS"), len("HOSTNAME"), len("ADDRESSES"), len("ENDPOINTS")}
	for _, r := range rows {
		for i, v := range [6]string{r.id, r.mtype, r.os, r.hostname, r.addrs, r.eps} {
			if len(v) > widths[i] {
				widths[i] = len(v)
			}
		}
	}
	fmtRow := func(vals [6]string) string {
		cols := make([]any, 0, 12)
		for i, v := range vals {
			cols = append(cols, widths[i], v)
		}
		return fmt.Sprintf("%-*s  %-*s  %-*s  %-*s  %-*s  %-*s", cols...)
	}

	lines := make([]string, 0, len(rows)+2)
	lines = append(lines, fmtRow([6]string{"ID", "TYPE", "OS", "HOSTNAME", "ADDRESSES", "ENDPOINTS"}))
	for _, r := range rows {
		lines = append(lines, fmtRow([6]string{r.id, r.mtype, r.os, r.hostname, r.addrs, r.eps}))
	}
	return lines
}

func printTable(affiliates []*pb.Affiliate, dec *decoder) {
	var lines []string
	if dec != nil {
		lines = decodedTableLines(affiliates, dec)
	} else {
		lines = tableLines(affiliates)
	}
	for _, l := range lines {
		fmt.Println(l)
	}
}

func sortByID(affiliates []*pb.Affiliate) []*pb.Affiliate {
	sorted := append([]*pb.Affiliate(nil), affiliates...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].GetId() < sorted[j].GetId() })
	return sorted
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
