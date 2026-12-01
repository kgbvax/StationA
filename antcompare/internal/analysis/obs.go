package analysis

import (
	"sort"
	"strings"
	"time"
)

// ipair is a Pair with the block indices it came from.
type ipair struct {
	Pair
	ka, kb int
}

type runData struct {
	run   Run
	obs   []Obs // deduplicated, counterpart upper-cased
	pairs []ipair
}

// blockObs is the mean observation y_ck of one counterpart in one block.
type blockObs struct {
	k    int
	side string
	call string
	sum  float64
	n    int
}

func (b *blockObs) y() float64 { return b.sum / float64(b.n) }

func dedupe(r Run) []Obs {
	seen := map[string]bool{}
	out := make([]Obs, 0, len(r.Obs))
	for _, o := range r.Obs {
		o.Counterpart = strings.ToUpper(strings.TrimSpace(o.Counterpart))
		key := o.Dir + "|" + o.Counterpart + "|" + o.Slot.UTC().Format(time.RFC3339Nano)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, o)
	}
	return out
}

func buildRun(r Run, o Options) runData {
	rd := runData{run: r, obs: dedupe(r)}
	blocks := map[int]Block{}
	for _, b := range r.Blocks {
		blocks[b.Index] = b
	}
	callB := strings.ToUpper(r.CallB)
	for _, dir := range []string{DirTX, DirRX} {
		maxGap := o.MaxGapTX
		if dir == DirRX {
			maxGap = o.MaxGapRX
		}
		type cpData struct {
			blocks map[int]*blockObs
			loc    *Obs
			slots  map[int][]int64
		}
		cps := map[string]*cpData{}
		for i := range rd.obs {
			ob := rd.obs[i]
			if ob.Dir != dir {
				continue
			}
			d := cps[ob.Counterpart]
			if d == nil {
				d = &cpData{blocks: map[int]*blockObs{}, slots: map[int][]int64{}}
				cps[ob.Counterpart] = d
			}
			b := d.blocks[ob.Block]
			if b == nil {
				call := ob.Call
				if call == "" {
					call = blocks[ob.Block].Call
				}
				b = &blockObs{k: ob.Block, side: ob.Side, call: strings.ToUpper(call)}
				d.blocks[ob.Block] = b
			}
			b.sum += float64(ob.SNR)
			b.n++
			d.slots[ob.Block] = append(d.slots[ob.Block], ob.Slot.UnixNano())
			if d.loc == nil && ob.HasLoc {
				d.loc = &rd.obs[i]
			}
		}
		names := make([]string, 0, len(cps))
		for n := range cps {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, name := range names {
			d := cps[name]
			mid := func(k int) time.Time {
				if b, ok := blocks[k]; ok {
					return b.Start.Add(b.End.Sub(b.Start) / 2)
				}
				var s int64
				for _, v := range d.slots[k] {
					s += v / int64(len(d.slots[k]))
				}
				return time.Unix(0, s).UTC()
			}
			var as, bs []*blockObs
			for _, b := range d.blocks {
				if b.side == SideA {
					as = append(as, b)
				} else if b.side == SideB {
					bs = append(bs, b)
				}
			}
			type cand struct {
				a, b *blockObs
				gap  int
				tg   time.Duration
			}
			var cands []cand
			for _, x := range as {
				for _, y := range bs {
					g := x.k - y.k
					if g < 0 {
						g = -g
					}
					if g > maxGap {
						continue
					}
					tg := mid(x.k).Sub(mid(y.k))
					if tg < 0 {
						tg = -tg
					}
					if dir == DirTX && tg > o.MaxGapTXTime {
						continue
					}
					cands = append(cands, cand{x, y, g, tg})
				}
			}
			sort.Slice(cands, func(i, j int) bool {
				ci, cj := cands[i], cands[j]
				if ci.tg != cj.tg {
					return ci.tg < cj.tg
				}
				if ci.gap != cj.gap {
					return ci.gap < cj.gap
				}
				if ci.a.k != cj.a.k {
					return ci.a.k < cj.a.k
				}
				return ci.b.k < cj.b.k
			})
			used := map[*blockObs]bool{}
			for _, c := range cands {
				if used[c.a] || used[c.b] {
					continue
				}
				used[c.a], used[c.b] = true, true
				ma, mb := mid(c.a.k), mid(c.b.k)
				p := Pair{
					Run: r.ID, Dir: dir, Station: name,
					Delta: c.b.y() - c.a.y(), YA: c.a.y(), YB: c.b.y(),
					Gap: c.gap, AFirst: c.a.k < c.b.k,
					Mid: ma.Add(mb.Sub(ma) / 2),
				}
				if dir == DirTX && callB != "" {
					if c.b.call == callB {
						p.X = 1
					} else if c.a.call == callB {
						p.X = -1
					}
				}
				if d.loc != nil {
					p.HasLoc, p.DistKm, p.AzDeg = true, d.loc.DistKm, d.loc.AzDeg
					p.PathClass = ClassifyPath(p.Mid, r.Lat, r.Lon, d.loc.Lat, d.loc.Lon)
				}
				rd.pairs = append(rd.pairs, ipair{p, c.a.k, c.b.k})
			}
		}
	}
	return rd
}
