// hf.go renders trending Hugging Face models matched to the user's GPUs.
package ui

import (
	"fmt"
	"io"
)

// HFModelRow holds one formatted Hugging Face model row.
type HFModelRow struct {
	ID, GPU, Size, Format, Fit string
}

// renderHFSection draws the Hugging Face discovery list inside the status frame.
func renderHFSection(w io.Writer, p palette, rows []HFModelRow, query, errMsg string) {
	title := "HUGGING FACE"
	if query != "" {
		title = "HUGGING FACE · " + query
	}
	fmt.Fprintln(w, "  "+p.Orange+title+p.Reset)
	if errMsg != "" {
		fmt.Fprintln(w, "  "+p.Amber+errMsg+p.Reset)
		return
	}
	if len(rows) == 0 {
		fmt.Fprintln(w, "  "+p.Slate+"No trending Hugging Face models fit your GPUs."+p.Reset)
		return
	}
	fmt.Fprintln(w, "    "+p.Slate+"MODEL                                 GPU   SIZE     FORMAT  RUNS ON"+p.Reset)
	for i, r := range rows {
		prefix, nameColor := "  ", p.White
		if i == 0 {
			prefix, nameColor = p.Orange+"▸ "+p.Reset, p.White+p.Bold
		}
		fitColor := p.Mint
		if r.Fit != "GPU" {
			fitColor = p.Amber
		}
		fmt.Fprintf(w, "  %s%s%-36s%s  %s%-4s%s  %7s  %-6s  %s%s%s\n",
			prefix, nameColor, trimStr(r.ID, 36), p.Reset,
			p.Cyan, r.GPU, p.Reset, r.Size, r.Format, fitColor, r.Fit, p.Reset)
	}
}
