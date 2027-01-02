package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/gomedium"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// rankPalette 每日随机深色配色主题（下半幅渐变底色 + 杂志刊头/冠军强调色）。
type rankPalette struct {
	Key      string
	Name     string
	BaseTop  color.NRGBA
	BaseBot  color.NRGBA
	Accent   color.NRGBA
	Subtitle color.NRGBA
	Meta     color.NRGBA
}

// 12 套精选电影杂志深色系主题，每日随机切换且保证连续两天绝不重色。
var rankPalettes = []rankPalette{
	{
		Key:      "obsidian-gold",
		Name:     "曜黑暖金",
		BaseTop:  color.NRGBA{14, 16, 22, 255},
		BaseBot:  color.NRGBA{10, 12, 18, 255},
		Accent:   color.NRGBA{235, 184, 82, 255},
		Subtitle: color.NRGBA{235, 224, 200, 235},
		Meta:     color.NRGBA{176, 180, 192, 205},
	},
	{
		Key:      "abyss-blue",
		Name:     "极夜深海蓝",
		BaseTop:  color.NRGBA{11, 22, 38, 255},
		BaseBot:  color.NRGBA{7, 15, 28, 255},
		Accent:   color.NRGBA{96, 198, 255, 255},
		Subtitle: color.NRGBA{210, 232, 250, 235},
		Meta:     color.NRGBA{156, 182, 208, 205},
	},
	{
		Key:      "burgundy-wine",
		Name:     "勃艮第酒红",
		BaseTop:  color.NRGBA{32, 13, 20, 255},
		BaseBot:  color.NRGBA{20, 8, 14, 255},
		Accent:   color.NRGBA{246, 152, 132, 255},
		Subtitle: color.NRGBA{244, 218, 214, 235},
		Meta:     color.NRGBA{196, 164, 170, 205},
	},
	{
		Key:      "emerald-forest",
		Name:     "祖母绿森林",
		BaseTop:  color.NRGBA{12, 28, 24, 255},
		BaseBot:  color.NRGBA{8, 19, 17, 255},
		Accent:   color.NRGBA{102, 224, 174, 255},
		Subtitle: color.NRGBA{214, 238, 226, 235},
		Meta:     color.NRGBA{158, 190, 178, 205},
	},
	{
		Key:      "midnight-violet",
		Name:     "暗夜紫罗兰",
		BaseTop:  color.NRGBA{24, 16, 38, 255},
		BaseBot:  color.NRGBA{15, 10, 26, 255},
		Accent:   color.NRGBA{204, 156, 255, 255},
		Subtitle: color.NRGBA{232, 218, 248, 235},
		Meta:     color.NRGBA{178, 166, 202, 205},
	},
	{
		Key:      "pine-slate",
		Name:     "冷岩松绿",
		BaseTop:  color.NRGBA{16, 26, 28, 255},
		BaseBot:  color.NRGBA{10, 18, 20, 255},
		Accent:   color.NRGBA{154, 222, 196, 255},
		Subtitle: color.NRGBA{218, 234, 232, 235},
		Meta:     color.NRGBA{166, 186, 188, 205},
	},
	{
		Key:      "caramel-bronze",
		Name:     "焦糖古铜",
		BaseTop:  color.NRGBA{30, 20, 14, 255},
		BaseBot:  color.NRGBA{19, 12, 9, 255},
		Accent:   color.NRGBA{242, 176, 106, 255},
		Subtitle: color.NRGBA{242, 226, 206, 235},
		Meta:     color.NRGBA{194, 174, 156, 205},
	},
	{
		Key:      "velvet-rose",
		Name:     "暗樱玫瑰",
		BaseTop:  color.NRGBA{34, 17, 26, 255},
		BaseBot:  color.NRGBA{22, 11, 18, 255},
		Accent:   color.NRGBA{250, 162, 192, 255},
		Subtitle: color.NRGBA{246, 222, 232, 235},
		Meta:     color.NRGBA{196, 168, 182, 205},
	},
	{
		Key:      "indigo-dusk",
		Name:     "深渊靛紫",
		BaseTop:  color.NRGBA{16, 20, 44, 255},
		BaseBot:  color.NRGBA{10, 13, 30, 255},
		Accent:   color.NRGBA{140, 168, 255, 255},
		Subtitle: color.NRGBA{218, 226, 250, 235},
		Meta:     color.NRGBA{164, 176, 210, 205},
	},
	{
		Key:      "basalt-steel",
		Name:     "玄岩灰蓝",
		BaseTop:  color.NRGBA{20, 24, 32, 255},
		BaseBot:  color.NRGBA{13, 16, 22, 255},
		Accent:   color.NRGBA{174, 206, 242, 255},
		Subtitle: color.NRGBA{226, 232, 242, 235},
		Meta:     color.NRGBA{172, 180, 194, 205},
	},
	{
		Key:      "amber-espresso",
		Name:     "琥珀暗棕",
		BaseTop:  color.NRGBA{28, 18, 12, 255},
		BaseBot:  color.NRGBA{18, 11, 8, 255},
		Accent:   color.NRGBA{248, 198, 92, 255},
		Subtitle: color.NRGBA{244, 230, 202, 235},
		Meta:     color.NRGBA{192, 176, 152, 205},
	},
	{
		Key:      "peacock-teal",
		Name:     "孔雀夜青",
		BaseTop:  color.NRGBA{10, 27, 34, 255},
		BaseBot:  color.NRGBA{6, 18, 24, 255},
		Accent:   color.NRGBA{72, 222, 212, 255},
		Subtitle: color.NRGBA{210, 238, 238, 235},
		Meta:     color.NRGBA{154, 192, 196, 205},
	},
}

type posterFontKit struct {
	cjkSerif      *sfnt.Font
	cjkHeavy      *sfnt.Font
	cjkReg        *sfnt.Font
	latHeavy      *sfnt.Font
	latMed        *sfnt.Font
	serifFauxBold bool
	heavyFauxBold bool
}

var (
	posterFontOnce sync.Once
	posterFontInst *posterFontKit
)

func getPosterFonts(dataDir string) *posterFontKit {
	posterFontOnce.Do(func() {
		posterFontInst = loadPosterFonts(dataDir)
	})
	return posterFontInst
}

func loadPosterFonts(dataDir string) *posterFontKit {
	latHeavy, _ := sfnt.Parse(gobold.TTF)
	latMed, _ := sfnt.Parse(gomedium.TTF)

	// 收集候选字体目录（优先容器 /config/fonts 封面字体目录，其次镜像自带 /usr/share/novaemby/fonts 与插件数据目录）
	dirs := []string{}
	if dataDir != "" {
		dirs = append(dirs, filepath.Join(dataDir, "fonts"))
		// 通常插件数据目录为 /config/plugins/<id>/data，反推 /config/fonts
		cfgFonts := filepath.Clean(filepath.Join(dataDir, "..", "..", "..", "fonts"))
		dirs = append(dirs, cfgFonts)
	}
	dirs = append(dirs, "/config/fonts", "/usr/share/novaemby/fonts")

	findCJK := func(names []string, extraPaths []string) *sfnt.Font {
		for _, dir := range dirs {
			for _, name := range names {
				if f := tryLoadFontFile(filepath.Join(dir, name), true); f != nil {
					return f
				}
			}
		}
		for _, p := range extraPaths {
			if f := tryLoadFontFile(p, true); f != nil {
				return f
			}
		}
		return nil
	}

	cjkHeavy := findCJK(
		[]string{"NotoSansSC-Bold.otf", "NotoSansSC-Black.otf", "NotoSansCJKsc-Bold.otf", "NotoSansSC-Medium.otf"},
		[]string{
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc",
			"/usr/share/fonts/noto-cjk/NotoSansCJK-Bold.ttc",
			"/usr/share/fonts/truetype/noto/NotoSansCJK-Bold.ttc",
			"/System/Library/Fonts/Hiragino Sans GB.ttc",
			"/System/Library/Fonts/STHeiti Medium.ttc",
			"/System/Library/AssetsV2/com_apple_MobileAsset_Font7/3419f2a427639ad8c8e139149a287865a90fa17e.asset/AssetData/PingFang.ttc",
		},
	)
	cjkReg := findCJK(
		[]string{"NotoSansSC-Medium.otf", "NotoSansSC-Regular.otf", "NotoSansSC-Light.otf", "NotoSansSC-Bold.otf"},
		[]string{
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
			"/System/Library/Fonts/Hiragino Sans GB.ttc",
			"/System/Library/Fonts/STHeiti Light.ttc",
			"/System/Library/AssetsV2/com_apple_MobileAsset_Font7/3419f2a427639ad8c8e139149a287865a90fa17e.asset/AssetData/PingFang.ttc",
		},
	)
	cjkSerif := findCJK(
		[]string{"NotoSerifSC-Bold.otf", "NotoSerifSC-Black.otf", "NotoSerifCJKsc-Bold.otf"},
		[]string{
			"/usr/share/fonts/opentype/noto/NotoSerifCJK-Bold.ttc",
			"/usr/share/fonts/noto-cjk/NotoSerifCJK-Bold.ttc",
			"/System/Library/AssetsV2/com_apple_MobileAsset_Font7/857d6c90171c328a4892c1492291d34e401d7f25.asset/AssetData/SimSong.ttc",
			"/System/Library/Fonts/Supplemental/Songti.ttc",
		},
	)

	fk := &posterFontKit{
		cjkSerif: cjkSerif,
		cjkHeavy: cjkHeavy,
		cjkReg:   cjkReg,
		latHeavy: latHeavy,
		latMed:   latMed,
	}
	if fk.cjkHeavy == nil {
		fk.cjkHeavy = fk.cjkReg
	}
	if fk.cjkReg == nil {
		fk.cjkReg = fk.cjkHeavy
	}
	if fk.cjkHeavy == nil {
		fk.cjkHeavy = fk.latHeavy
		fk.cjkReg = fk.latMed
	}
	if fk.cjkSerif == nil {
		fk.cjkSerif = fk.cjkHeavy
		// 仅依赖镜像默认 NotoSansSC-Medium 时，对大标题轻度加粗以保持杂志封面气势
		fk.serifFauxBold = true
	}
	if fk.cjkHeavy == fk.cjkReg {
		fk.heavyFauxBold = true
	}
	return fk
}

func tryLoadFontFile(path string, requireCJK bool) *sfnt.Font {
	data, err := os.ReadFile(path)
	if err != nil || len(data) < 64 {
		return nil
	}
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".ttc") || strings.HasSuffix(lower, ".otc") {
		col, err := sfnt.ParseCollection(data)
		if err != nil || col.NumFonts() == 0 {
			return nil
		}
		for i := 0; i < col.NumFonts(); i++ {
			f, err := col.Font(i)
			if err != nil {
				continue
			}
			if !requireCJK || fontHasCJK(f) {
				return f
			}
		}
		return nil
	}
	f, err := sfnt.Parse(data)
	if err != nil {
		return nil
	}
	if requireCJK && !fontHasCJK(f) {
		return nil
	}
	return f
}

func fontHasCJK(f *sfnt.Font) bool {
	if f == nil {
		return false
	}
	var buf sfnt.Buffer
	for _, r := range []rune{'每', '日', '播', '放', '榜', '电', '影', '剧'} {
		idx, err := f.GlyphIndex(&buf, r)
		if err != nil || idx == 0 {
			return false
		}
	}
	return true
}

func makePosterFace(f *sfnt.Font, size float64) font.Face {
	face, err := opentype.NewFace(f, &opentype.FaceOptions{
		Size:    size,
		DPI:     72,
		Hinting: font.HintingFull,
	})
	if err != nil {
		fallback, _ := sfnt.Parse(gobold.TTF)
		face, _ = opentype.NewFace(fallback, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	}
	return face
}

func isASCII(s string) bool {
	for _, r := range s {
		if r > 0x7E {
			return false
		}
	}
	return true
}

type posterEntry struct {
	Rank   int
	Title  string
	Users  int
	Plays  int
	Hours  float64
	Unit   string // "次" / "集"
	Poster image.Image
}

type posterInput struct {
	Masthead    string // 如 "NOVAEMBY MAGAZINE · ISSUE 01.02"
	Headline    string // 如 "每 日 播 放 榜"
	SummaryLine string // 如 "昨日 18 位观众 · 46 次播放 · 32.5 小时 | 双冠：《片1》×《片2》"
	Movies      []posterEntry
	Shows       []posterEntry
}

// renderStyle10Poster 严格按已确认的「风格 10 · 电影杂志全幅封面（1080 × 1350，4:5）」渲染榜单海报并编码为 JPEG。
func renderStyle10Poster(in posterInput, pal rankPalette, fk *posterFontKit) ([]byte, error) {
	const w, h = 1080, 1350
	dst := image.NewRGBA(image.Rect(0, 0, w, h))

	// 1. 底部深色渐变背景（从 BaseTop 平滑过渡到 BaseBot）
	for y := 0; y < h; y++ {
		ny := float64(y) / float64(h)
		c := lerpNRGBA(pal.BaseTop, pal.BaseBot, ny)
		for x := 0; x < w; x++ {
			off := dst.PixOffset(x, y)
			dst.Pix[off], dst.Pix[off+1], dst.Pix[off+2], dst.Pix[off+3] = c.R, c.G, c.B, 255
		}
	}

	// 2. 上半幅：电影#1（左半幅）+ 剧集#1（右半幅）无框全出血拼接渐变融合；
	//    若只有电影或只有剧集，则由单冠军铺满上半幅。
	const heroH = 660
	var leftHero, rightHero *image.RGBA
	hasMovie := len(in.Movies) > 0
	hasShow := len(in.Shows) > 0
	if hasMovie && hasShow {
		leftHero = resizePosterCover(ensurePosterImg(in.Movies[0], pal, fk), w/2, heroH)
		rightHero = resizePosterCover(ensurePosterImg(in.Shows[0], pal, fk), w/2, heroH)
	} else if hasMovie {
		fullHero := resizePosterCover(ensurePosterImg(in.Movies[0], pal, fk), w, heroH)
		leftHero = fullHero
		rightHero = fullHero
	} else if hasShow {
		fullHero := resizePosterCover(ensurePosterImg(in.Shows[0], pal, fk), w, heroH)
		leftHero = fullHero
		rightHero = fullHero
	}

	if leftHero != nil {
		dualMode := hasMovie && hasShow
		for y := 0; y < heroH; y++ {
			ny := float64(y) / float64(heroH)
			topFade := 0.0
			if ny < 0.22 {
				topFade = (1.0 - ny/0.22) * 0.55
			}
			botFade := 0.0
			if ny > 0.30 {
				t := (ny - 0.30) / 0.70
				botFade = math.Pow(t, 1.55)
			}
			fade := clampF(topFade + botFade)
			bgAtY := lerpNRGBA(pal.BaseTop, pal.BaseBot, float64(y)/float64(h))
			for x := 0; x < w; x++ {
				var sr, sg, sb uint8
				if dualMode {
					if x < w/2 {
						off := leftHero.PixOffset(x, y)
						sr, sg, sb = leftHero.Pix[off], leftHero.Pix[off+1], leftHero.Pix[off+2]
					} else {
						off := rightHero.PixOffset(x-w/2, y)
						sr, sg, sb = rightHero.Pix[off], rightHero.Pix[off+1], rightHero.Pix[off+2]
					}
				} else {
					off := leftHero.PixOffset(x, y)
					sr, sg, sb = leftHero.Pix[off], leftHero.Pix[off+1], leftHero.Pix[off+2]
				}
				seam := 0.0
				if dualMode {
					centerDist := math.Abs(float64(x) - float64(w/2))
					if centerDist < 36 {
						seam = (1.0 - centerDist/36.0) * 0.55
					}
				}
				mix := clampF(fade + seam*(1-fade))
				r := uint8(float64(sr)*(1-mix) + float64(bgAtY.R)*mix)
				g := uint8(float64(sg)*(1-mix) + float64(bgAtY.G)*mix)
				b := uint8(float64(sb)*(1-mix) + float64(bgAtY.B)*mix)
				doff := dst.PixOffset(x, y)
				dst.Pix[doff], dst.Pix[doff+1], dst.Pix[doff+2], dst.Pix[doff+3] = r, g, b, 255
			}
		}
	}

	// 3. 顶部杂志刊头（纯英文用拉丁粗体，含中文则自动切 CJK 粗体防方框）
	mastFont := fk.latHeavy
	if !isASCII(in.Masthead) {
		mastFont = fk.cjkHeavy
	}
	fMast := makePosterFace(mastFont, 20)
	defer fMast.Close()
	drawPosterTextShadow(dst, fMast, truncatePosterText(fMast, in.Masthead, float64(w-120)), float64(w/2), 54, pal.Accent, 1, 2, 185, false)
	drawPosterHLine(dst, 56, w-56, 72, 1, color.NRGBA{255, 255, 255, 90})

	// 4. 左右冠军小铭牌
	fTag := makePosterFace(fk.latHeavy, 14)
	defer fTag.Close()
	fChamp := makePosterFace(fk.cjkHeavy, 28)
	defer fChamp.Close()
	if hasMovie {
		drawPosterTextShadow(dst, fTag, "MOVIE NO.1", 56, 408, pal.Accent, 0, 1, 180, false)
		drawPosterTextShadow(dst, fChamp, truncatePosterText(fChamp, in.Movies[0].Title, 440), 56, 442, color.NRGBA{255, 255, 255, 255}, 0, 2, 200, fk.heavyFauxBold)
	}
	if hasShow {
		drawPosterTextShadow(dst, fTag, "SERIES NO.1", float64(w-56), 408, pal.Accent, 2, 1, 180, false)
		drawPosterTextShadow(dst, fChamp, truncatePosterText(fChamp, in.Shows[0].Title, 440), float64(w-56), 442, color.NRGBA{255, 255, 255, 255}, 2, 2, 200, fk.heavyFauxBold)
	}

	// 5. 封面中央视觉大标题 + 概览副行
	fHero := makePosterFace(fk.cjkSerif, 94)
	defer fHero.Close()
	headline := in.Headline
	if strings.TrimSpace(headline) == "" {
		headline = "每 日 播 放 榜"
	}
	drawPosterTextShadow(dst, fHero, headline, float64(w/2), 532, color.NRGBA{255, 255, 255, 255}, 1, 6, 220, fk.serifFauxBold)

	fSub := makePosterFace(fk.cjkReg, 20)
	defer fSub.Close()
	drawPosterText(dst, fSub, truncatePosterText(fSub, in.SummaryLine, float64(w-112)), float64(w/2), 580, pal.Subtitle, 1, false)

	// 6. 下半幅两排海报书架：热门电影 Top 5 + 热门剧集 Top 5
	fSec := makePosterFace(fk.cjkHeavy, 22)
	defer fSec.Close()
	fSecEn := makePosterFace(fk.latHeavy, 14)
	defer fSecEn.Close()
	fRank := makePosterFace(fk.latHeavy, 34)
	defer fRank.Close()
	fTitle := makePosterFace(fk.cjkHeavy, 17)
	defer fTitle.Close()
	fMeta := makePosterFace(fk.cjkReg, 13)
	defer fMeta.Close()
	fEmpty := makePosterFace(fk.cjkReg, 18)
	defer fEmpty.Close()

	drawMagRow := func(y int, label, en, emptyText string, items []posterEntry) {
		drawPosterText(dst, fSec, label, 56, float64(y), color.NRGBA{255, 255, 255, 245}, 0, fk.heavyFauxBold)
		drawPosterText(dst, fSecEn, en, float64(w-56), float64(y-1), pal.Accent, 2, false)
		drawPosterHLine(dst, 56, w-56, y+14, 1, color.NRGBA{255, 255, 255, 36})

		if len(items) == 0 {
			fillPosterRR(dst, 56, float64(y+36), float64(w-112), 210, 12, color.NRGBA{255, 255, 255, 10})
			strokePosterRR(dst, 56, float64(y+36), float64(w-112), 210, 12, 1, color.NRGBA{255, 255, 255, 24})
			drawPosterText(dst, fEmpty, emptyText, float64(w/2), float64(y+148), pal.Meta, 1, false)
			return
		}

		const pw, ph, gap = 178, 238, 20
		count := len(items)
		if count > 5 {
			count = 5
		}
		for i := 0; i < count; i++ {
			it := items[i]
			px := 56 + i*(pw+gap)
			py := y + 28
			drawRoundedPoster(dst, ensurePosterImg(it, pal, fk), px, py, pw, ph, 10, 16, 0.5, 0.45, color.NRGBA{255, 255, 255, 45})
			rc := color.NRGBA{255, 255, 255, 245}
			if i == 0 {
				rc = pal.Accent
			}
			drawPosterTextShadow(dst, fRank, fmt.Sprintf("%d", i+1), float64(px+12), float64(py+ph-12), rc, 0, 2, 200, false)
			drawPosterText(dst, fTitle, truncatePosterText(fTitle, it.Title, float64(pw)), float64(px), float64(py+ph+26), color.NRGBA{246, 246, 250, 245}, 0, false)
			drawPosterText(dst, fMeta, fmt.Sprintf("%d人 · %d%s · %.1fh", it.Users, it.Plays, it.Unit, it.Hours), float64(px), float64(py+ph+46), pal.Meta, 0, false)
		}
	}

	drawMagRow(642, "热门电影", "MOVIES TOP 5", "本周期暂无电影播放记录", in.Movies)
	drawMagRow(990, "热门剧集", "SERIES TOP 5", "本周期暂无剧集播放记录", in.Shows)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 90}); err != nil {
		return nil, fmt.Errorf("编码榜单海报 JPEG 失败: %w", err)
	}
	return buf.Bytes(), nil
}

// ensurePosterImg 当条目缺海报时，生成与当日深色主题协调的带首字渐变占位图。
func ensurePosterImg(it posterEntry, pal rankPalette, fk *posterFontKit) image.Image {
	if it.Poster != nil {
		return it.Poster
	}
	const pw, ph = 300, 450
	img := image.NewRGBA(image.Rect(0, 0, pw, ph))
	cTop := color.NRGBA{
		R: uint8(min(255, int(pal.BaseTop.R)+28+int(pal.Accent.R)/7)),
		G: uint8(min(255, int(pal.BaseTop.G)+28+int(pal.Accent.G)/7)),
		B: uint8(min(255, int(pal.BaseTop.B)+32+int(pal.Accent.B)/7)),
		A: 255,
	}
	cBot := color.NRGBA{
		R: uint8(max(0, int(pal.BaseBot.R)+6)),
		G: uint8(max(0, int(pal.BaseBot.G)+6)),
		B: uint8(max(0, int(pal.BaseBot.B)+10)),
		A: 255,
	}
	for y := 0; y < ph; y++ {
		ny := float64(y) / float64(ph)
		c := lerpNRGBA(cTop, cBot, ny)
		for x := 0; x < pw; x++ {
			off := img.PixOffset(x, y)
			img.Pix[off], img.Pix[off+1], img.Pix[off+2], img.Pix[off+3] = c.R, c.G, c.B, 255
		}
	}
	// 中央首字水印
	rs := []rune(strings.TrimSpace(it.Title))
	initial := "N"
	if len(rs) > 0 {
		initial = string(rs[0])
	}
	fBig := makePosterFace(fk.cjkHeavy, 112)
	defer fBig.Close()
	drawPosterText(img, fBig, initial, float64(pw/2), 235, color.NRGBA{pal.Accent.R, pal.Accent.G, pal.Accent.B, 175}, 1, false)

	fCap := makePosterFace(fk.cjkReg, 20)
	defer fCap.Close()
	drawPosterText(img, fCap, truncatePosterText(fCap, it.Title, 240), float64(pw/2), 316, color.NRGBA{240, 242, 248, 220}, 1, false)
	return img
}

// ───────── 纯 Go NRGBA 抗锯齿绘图原语 ─────────

func clampF(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func lerpU8(a, b uint8, t float64) uint8 {
	return uint8(math.Round(float64(a)*(1-t) + float64(b)*t))
}

func lerpNRGBA(a, b color.NRGBA, t float64) color.NRGBA {
	t = clampF(t)
	return color.NRGBA{lerpU8(a.R, b.R, t), lerpU8(a.G, b.G, t), lerpU8(a.B, b.B, t), lerpU8(a.A, b.A, t)}
}

func blendPosterPx(dst *image.RGBA, x, y int, c color.NRGBA, alpha float64) {
	b := dst.Bounds()
	if x < b.Min.X || y < b.Min.Y || x >= b.Max.X || y >= b.Max.Y {
		return
	}
	a := (float64(c.A) / 255.0) * clampF(alpha)
	if a <= 0.001 {
		return
	}
	off := dst.PixOffset(x, y)
	if a >= 0.999 {
		dst.Pix[off] = c.R
		dst.Pix[off+1] = c.G
		dst.Pix[off+2] = c.B
		dst.Pix[off+3] = 255
		return
	}
	inv := 1.0 - a
	dst.Pix[off] = uint8(math.Round(float64(c.R)*a + float64(dst.Pix[off])*inv))
	dst.Pix[off+1] = uint8(math.Round(float64(c.G)*a + float64(dst.Pix[off+1])*inv))
	dst.Pix[off+2] = uint8(math.Round(float64(c.B)*a + float64(dst.Pix[off+2])*inv))
	dst.Pix[off+3] = 255
}

func sdRoundedRect(px, py, cx, cy, hw, hh, r float64) float64 {
	dx := math.Abs(px-cx) - (hw - r)
	dy := math.Abs(py-cy) - (hh - r)
	return math.Hypot(math.Max(dx, 0), math.Max(dy, 0)) + math.Min(math.Max(dx, dy), 0) - r
}

func fillPosterRR(dst *image.RGBA, x, y, w, h, r float64, c color.NRGBA) {
	cx, cy, hw, hh := x+w/2, y+h/2, w/2, h/2
	x0, y0 := int(math.Floor(x))-1, int(math.Floor(y))-1
	x1, y1 := int(math.Ceil(x+w))+1, int(math.Ceil(y+h))+1
	for py := y0; py <= y1; py++ {
		for px := x0; px <= x1; px++ {
			d := sdRoundedRect(float64(px)+0.5, float64(py)+0.5, cx, cy, hw, hh, r)
			if d < 0.75 {
				blendPosterPx(dst, px, py, c, clampF(0.5-d))
			}
		}
	}
}

func strokePosterRR(dst *image.RGBA, x, y, w, h, r, thick float64, c color.NRGBA) {
	cx, cy, hw, hh, ht := x+w/2, y+h/2, w/2, h/2, thick/2
	x0, y0 := int(math.Floor(x-thick))-1, int(math.Floor(y-thick))-1
	x1, y1 := int(math.Ceil(x+w+thick))+1, int(math.Ceil(y+h+thick))+1
	for py := y0; py <= y1; py++ {
		for px := x0; px <= x1; px++ {
			d := math.Abs(sdRoundedRect(float64(px)+0.5, float64(py)+0.5, cx, cy, hw, hh, r)) - ht
			if d < 0.75 {
				blendPosterPx(dst, px, py, c, clampF(0.5-d))
			}
		}
	}
}

func shadowPosterRR(dst *image.RGBA, x, y, w, h, r, dx, dy, blur, opacity float64, col color.NRGBA) {
	cx, cy, hw, hh := x+dx+w/2, y+dy+h/2, w/2, h/2
	pad := blur * 2.2
	x0, y0 := int(math.Floor(x+dx-pad)), int(math.Floor(y+dy-pad))
	x1, y1 := int(math.Ceil(x+dx+w+pad)), int(math.Ceil(y+dy+h+pad))
	for py := y0; py <= y1; py++ {
		for px := x0; px <= x1; px++ {
			d := sdRoundedRect(float64(px)+0.5, float64(py)+0.5, cx, cy, hw, hh, r)
			if d < pad {
				a := opacity
				if d > 0 {
					t := d / blur
					a = opacity * math.Exp(-t*t*0.85)
				}
				if a > 0.004 {
					blendPosterPx(dst, px, py, col, a)
				}
			}
		}
	}
}

func drawPosterHLine(dst *image.RGBA, x0, x1, y, thick int, c color.NRGBA) {
	for dy := 0; dy < thick; dy++ {
		for x := x0; x < x1; x++ {
			blendPosterPx(dst, x, y+dy, c, 1)
		}
	}
}

func resizePosterCover(src image.Image, w, h int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := float64(sb.Dx()), float64(sb.Dy())
	if sw <= 0 || sh <= 0 {
		return image.NewRGBA(image.Rect(0, 0, w, h))
	}
	tw, th := float64(w), float64(h)
	sc := math.Max(tw/sw, th/sh)
	cw, ch := tw/sc, th/sc
	sx0 := sb.Min.X + int(math.Round((sw-cw)/2))
	sy0 := sb.Min.Y + int(math.Round((sh-ch)/2))
	crop := image.Rect(sx0, sy0, sx0+max(1, int(math.Round(cw))), sy0+max(1, int(math.Round(ch))))
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, crop, draw.Over, nil)
	return dst
}

func drawRoundedPoster(dst *image.RGBA, src image.Image, x, y, w, h int, radius, shBlur, shAlpha, scrim float64, rim color.NRGBA) {
	if shAlpha > 0 {
		shadowPosterRR(dst, float64(x), float64(y), float64(w), float64(h), radius, 0, shBlur*0.35, shBlur, shAlpha, color.NRGBA{0, 0, 0, 255})
	}
	sc := resizePosterCover(src, w, h)
	cx, cy, hw, hh := float64(w)/2, float64(h)/2, float64(w)/2, float64(h)/2
	for py := 0; py < h; py++ {
		ny := float64(py) / float64(h)
		s := 0.0
		if scrim > 0 && ny > 0.45 {
			t := (ny - 0.45) / 0.55
			s = t * t * scrim
		}
		for px := 0; px < w; px++ {
			d := sdRoundedRect(float64(px)+0.5, float64(py)+0.5, cx, cy, hw, hh, radius)
			if d >= 0.75 {
				continue
			}
			aa := clampF(0.5 - d)
			off := sc.PixOffset(px, py)
			r8 := uint8(float64(sc.Pix[off]) * (1 - s))
			g8 := uint8(float64(sc.Pix[off+1]) * (1 - s))
			b8 := uint8(float64(sc.Pix[off+2]) * (1 - s))
			blendPosterPx(dst, x+px, y+py, color.NRGBA{r8, g8, b8, 255}, aa)
		}
	}
	if rim.A > 0 {
		strokePosterRR(dst, float64(x)+0.5, float64(y)+0.5, float64(w)-1, float64(h)-1, radius, 1.2, rim)
	}
}

func measurePosterText(face font.Face, s string) float64 {
	return float64(font.MeasureString(face, s)) / 64.0
}

func truncatePosterText(face font.Face, s string, maxW float64) string {
	if measurePosterText(face, s) <= maxW {
		return s
	}
	rs := []rune(s)
	for len(rs) > 1 {
		rs = rs[:len(rs)-1]
		cand := string(rs) + "…"
		if measurePosterText(face, cand) <= maxW {
			return cand
		}
	}
	return "…"
}

func drawPosterText(dst *image.RGBA, face font.Face, s string, x, y float64, c color.NRGBA, align int, fauxBold bool) {
	if s == "" || face == nil {
		return
	}
	w := measurePosterText(face, s)
	switch align {
	case 1:
		x -= w / 2
	case 2:
		x -= w
	}
	// 必须使用非预乘 color.NRGBA 防止 font.Drawer 在高亮度半透明时 uint8 溢出
	d := &font.Drawer{
		Dst:  dst,
		Src:  image.NewUniform(c),
		Face: face,
		Dot:  fixed.Point26_6{X: fixed.Int26_6(math.Round(x * 64)), Y: fixed.Int26_6(math.Round(y * 64))},
	}
	d.DrawString(s)
	if fauxBold {
		d.Dot = fixed.Point26_6{X: fixed.Int26_6(math.Round((x + 0.85) * 64)), Y: fixed.Int26_6(math.Round(y * 64))}
		d.DrawString(s)
	}
}

func drawPosterTextShadow(dst *image.RGBA, face font.Face, s string, x, y float64, c color.NRGBA, align int, shOff float64, shAlpha uint8, fauxBold bool) {
	if s == "" || face == nil {
		return
	}
	shCol := color.NRGBA{0, 0, 0, shAlpha}
	drawPosterText(dst, face, s, x, y+shOff, shCol, align, fauxBold)
	if shOff >= 4 {
		drawPosterText(dst, face, s, x+1, y+shOff*0.5, color.NRGBA{0, 0, 0, shAlpha / 2}, align, fauxBold)
	}
	drawPosterText(dst, face, s, x, y, c, align, fauxBold)
}
