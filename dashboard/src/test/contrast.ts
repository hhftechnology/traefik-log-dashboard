// WCAG 2 contrast between two computed CSS colors, measured in the browser.
//
// Tailwind 4 and the YADS theme define colors in oklch, and getComputedStyle
// returns them in that form, so the colors are painted onto a 1x1 canvas and
// read back as sRGB bytes instead of being parsed by hand.
type Rgba = [number, number, number, number];

const canvas = document.createElement('canvas');
canvas.width = 1;
canvas.height = 1;
const context = canvas.getContext('2d', { willReadFrequently: true })!;

export function toRgba(color: string): Rgba {
  context.clearRect(0, 0, 1, 1);
  context.fillStyle = '#000';
  context.fillStyle = color;
  context.fillRect(0, 0, 1, 1);
  const [r, g, b, a] = context.getImageData(0, 0, 1, 1).data;
  return [r, g, b, a / 255];
}

function channel(value: number): number {
  const c = value / 255;
  return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
}

function luminance([r, g, b]: Rgba): number {
  return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b);
}

/** Composites a translucent foreground over an opaque background. */
function over(top: Rgba, bottom: Rgba): Rgba {
  const a = top[3];
  return [
    top[0] * a + bottom[0] * (1 - a),
    top[1] * a + bottom[1] * (1 - a),
    top[2] * a + bottom[2] * (1 - a),
    1,
  ];
}

export function contrastRatio(foreground: string, background: string): number {
  const bg = toRgba(background);
  const fg = over(toRgba(foreground), bg);
  const [light, dark] = [luminance(fg), luminance(bg)].sort((x, y) => y - x);
  return (light + 0.05) / (dark + 0.05);
}

/**
 * The first ancestor (or the element itself) with a visible background, so a
 * transparent element is measured against what is actually painted behind it.
 */
export function paintedBackground(element: Element): string {
  let node: Element | null = element;
  while (node) {
    const background = getComputedStyle(node).backgroundColor;
    if (toRgba(background)[3] > 0) return background;
    node = node.parentElement;
  }
  return getComputedStyle(document.body).backgroundColor || '#fff';
}

/** Contrast of an element's text against what is painted behind it. */
export function textContrast(element: Element): number {
  return contrastRatio(getComputedStyle(element).color, paintedBackground(element));
}
