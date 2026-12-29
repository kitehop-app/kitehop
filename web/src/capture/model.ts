export type Point = {x:number, y:number}
export type Rect = Point & {width:number, height:number}
export type Tool = 'select' | 'pen' | 'line' | 'arrow' | 'rect' | 'ellipse' | 'text'
export type Mark = {
  kind: Exclude<Tool,'select'>
  color: string
  weight: number
  angle?: number
  from: Point
  to: Point
  points?: Point[]
  text?: string
}
export type Drawing = {crop?:Rect, marks:Mark[]}
export type History = {past:Drawing[], present:Drawing, future:Drawing[]}
export const initial: History = {past:[], present:{marks:[]}, future:[]}

export function validRect(r:Rect) {
  return !!r && [r.x,r.y,r.width,r.height,r.x+r.width,r.y+r.height].every(Number.isSafeInteger)
    && r.width>0 && r.height>0
}

export function fit(view:{width:number,height:number}, w:number,h:number) {
  if (![view.width,view.height,w,h].every(n=>Number.isFinite(n) && n>0)) return
  const scale = Math.min(view.width/w,view.height/h)
  return {scale, x:(view.width-w*scale)/2,y:(view.height-h*scale)/2}
}

export function rasterSize(w:number,h:number,max:number) {
  const ratio = Math.min(1,8192/w,8192/h,Math.sqrt(max/(w*h)))
  return {width:Math.max(1,Math.floor(w*ratio)),height:Math.max(1,Math.floor(h*ratio))}
}

export function record(h:History, present:Drawing): History {
  const a=h.present.crop, b=present.crop
  if (present.marks===h.present.marks && a && b && a.x===b.x && a.y===b.y && a.width===b.width && a.height===b.height) return h
  return {past:[...h.past.slice(-79), h.present], present, future:[]}
}

export function step(h:History, redo:boolean): History {
  const {past,present,future} = h
  if (redo) return future.length ? {past:[...past,present],present:future[0],future:future.slice(1)} : h
  return past.length ? {past:past.slice(0,-1),present:past[past.length-1],future:[present,...future]} : h
}

export function inside(r:Rect,p:Point) {
  return p.x>=r.x && p.x<r.x+r.width && p.y>=r.y && p.y<r.y+r.height
}

export function clamp(p:Point,r:Rect): Point {
  return {x:Math.max(r.x,Math.min(r.x+r.width,p.x)),y:Math.max(r.y,Math.min(r.y+r.height,p.y))}
}

// Mouse hit testing uses half-open bounds. Drag endpoints may reach the full
// image extent, including the right and bottom edges.
export function between(a:Point,b:Point): Rect {
  return {x:Math.min(a.x,b.x),y:Math.min(a.y,b.y),width:Math.abs(a.x-b.x),height:Math.abs(a.y-b.y)}
}

export function windowAt(point:Point, windows:Rect[], screen:Rect): Rect {
  for (const r of windows) {
    if (!validRect(r) || !inside(r,point)) continue
    const clipped = between(clamp(r,screen),clamp({x:r.x+r.width,y:r.y+r.height},screen))
    if (clipped.width && clipped.height) return clipped
  }
  return screen
}

export const fontFace = 'system-ui, "PingFang SC", "Microsoft YaHei", sans-serif'
export const fontSize = (m:Mark) => Math.round(6.5*m.weight)

function arrowTips({from:a,to:b,weight}:Mark) {
  const angle = Math.atan2(a.y-b.y,a.x-b.x)
  const len = Math.min(5*weight, Math.hypot(a.x-b.x,a.y-b.y)*.6)
  return [-.53,.53].map(side=>({x:b.x+len*Math.cos(angle+side),y:b.y+len*Math.sin(angle+side)}))
}

function trace(c:CanvasRenderingContext2D, m:Mark) {
  const {from:a,to:b} = m
  const r = between(a,b)
  c.beginPath()
  // Build the path in image coordinates. Restoring the transform leaves
  // the current path intact for both stroke rendering and hit testing.
  if (m.angle) {
    const x=r.x+r.width/2,y=r.y+r.height/2
    c.save()
    c.translate(x,y)
    c.rotate(m.angle)
    c.translate(-x,-y)
  }
  switch (m.kind) {
    case 'rect':
      c.rect(r.x,r.y,r.width,r.height)
      break
    case 'ellipse':
      c.ellipse(r.x+r.width/2,r.y+r.height/2,r.width/2,r.height/2,0,0,2*Math.PI)
      break
    case 'pen':
      c.moveTo(a.x,a.y)
      for (const p of m.points ?? []) c.lineTo(p.x,p.y)
      c.lineTo(b.x,b.y)
      break
    case 'line':
    case 'arrow':
      c.moveTo(a.x,a.y)
      c.lineTo(b.x,b.y)
      if (m.kind==='arrow') {
        for (const tip of arrowTips(m)) {
          c.moveTo(b.x,b.y)
          c.lineTo(tip.x,tip.y)
        }
      }
      break
  }
  if (m.angle) c.restore()
}

// Preview and PNG export share the exact same drawing operations. Coordinates
// never depend on the preview canvas' (possibly downsampled) backing store.
export function paint(c:CanvasRenderingContext2D, marks:Mark[]) {
  c.lineCap = 'round'
  c.lineJoin = 'round'
  c.textBaseline = 'top'
  for (const m of marks) {
    if (m.kind==='text') {
      c.font = '600 '+fontSize(m)+'px '+fontFace
      c.fillStyle = m.color
      c.fillText(m.text ?? '',m.from.x,m.from.y)
    } else {
      c.strokeStyle = m.color
      c.lineWidth = m.weight
      trace(c,m)
      c.stroke()
    }
  }
}

export function hitMark(c:CanvasRenderingContext2D, marks:Mark[], p:Point, margin:number, tool:Tool = 'select') {
  c.save()
  c.resetTransform()
  c.lineCap = 'round'
  c.lineJoin = 'round'
  try {
    for (let i=marks.length-1;i>=0;i--) {
      const m = marks[i]
      if (tool!=='select' && m.kind!==tool) continue
      if (m.kind==='text') {
        c.font = '600 '+fontSize(m)+'px '+fontFace
        const width = c.measureText(m.text ?? '').width
        if (inside({...m.from, width, height:fontSize(m)*1.2},p)) return i
      } else {
        trace(c,m)
        c.lineWidth = m.weight+2*margin
        if (c.isPointInStroke(p.x,p.y)) return i
      }
    }
    return -1
  } finally {
    c.restore()
  }
}

// This focus ring belongs to the editor overlay only, never the export.
export function highlight(c:CanvasRenderingContext2D, m:Mark, scale:number) {
  const bounds = between(m.from,m.kind==='text' ? m.from : m.to)
  if (m.kind==='text') {
    c.font = '600 '+fontSize(m)+'px '+fontFace
    bounds.width = c.measureText(m.text ?? '').width
    bounds.height = fontSize(m)*1.2
  }
  let {x,y} = bounds
  let right = x+bounds.width, bottom = y+bounds.height
  for (const point of m.kind==='arrow' ? arrowTips(m) : m.points ?? []) {
    x = Math.min(x,point.x)
    y = Math.min(y,point.y)
    right = Math.max(right,point.x)
    bottom = Math.max(bottom,point.y)
  }
  const pad = 5/scale
  c.lineWidth = 1.5/scale
  c.strokeStyle = '#fff'
  c.shadowColor = '#142b4d'
  c.shadowBlur = 2
  c.setLineDash([pad,pad])
  c.strokeRect(x-pad,y-pad,right-x+2*pad,bottom-y+2*pad)
}

export async function toPNG(image:HTMLImageElement, crop:Rect, marks:Mark[]) {
  if (!validRect(crop) || crop.x<0 || crop.y<0 ||
    crop.x+crop.width>image.naturalWidth || crop.y+crop.height>image.naturalHeight) throw new Error('crop')
  const canvas = document.createElement('canvas')
  try {
    const {x,y,width,height} = crop
    canvas.width = width
    canvas.height = height
    const c = canvas.getContext('2d')
    if (!c) throw new Error('canvas')
    c.drawImage(image,x,y,width,height,0,0,width,height)
    c.translate(-x,-y)
    paint(c,marks)
    return await new Promise<Blob>((resolve,reject) => canvas.toBlob(blob =>
      blob ? resolve(blob) : reject(new Error('png')),'image/png'))
  } finally {
    canvas.width = canvas.height = 0
  }
}
