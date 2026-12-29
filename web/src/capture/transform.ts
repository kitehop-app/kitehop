import type {Mark, Point, Rect, Tool} from './model'

export type Handle = 'move'|'rotate'|'from'|'to'|'nw'|'n'|'ne'|'e'|'se'|'s'|'sw'|'w'
export type Edit = {index:number, source:Mark, handle:Handle}

export function geometric(kind:Tool) {
  return kind==='rect' || kind==='ellipse' || kind==='line' || kind==='arrow'
}

function spin(x:number,y:number,angle:number):Point {
  const c=Math.cos(angle),s=Math.sin(angle)
  return {x:x*c-y*s,y:x*s+y*c}
}

// Box endpoints are in axes through the centre. Segments instead store their
// two actual tips so changing direction also moves the arrowhead.
export function frame(m:Mark) {
  const {from:a,to:b}=m
  const x=(a.x+b.x)/2,y=(a.y+b.y)/2
  const dx=b.x-a.x,dy=b.y-a.y
  const segment=m.kind==='line'||m.kind==='arrow'
  return {x,y,segment,angle:segment?Math.atan2(dy,dx):m.angle??0,
    width:segment?Math.hypot(dx,dy):Math.abs(dx),height:segment?0:Math.abs(dy)}
}

function limit(delta:number, min:number, max:number) {
  // A previous rotation or crop may already clip part of the mark. Let
  // the user move it back in without snapping on the other axis.
  return Math.max(Math.min(min,0), Math.min(Math.max(0,max),delta))
}

export function editMark(edit:Edit, origin:Point, p:Point, crop:Rect, scale:number, shift=false):Mark {
  const {source:m,handle}=edit
  const {x,y,angle,width,height,segment}=frame(m)
  const dx=p.x-origin.x,dy=p.y-origin.y
  if (Math.hypot(dx,dy)*scale<2) return m
  const min=4/scale
  if (handle==='move') {
    const c=Math.abs(Math.cos(angle)),s=Math.abs(Math.sin(angle))
    const extent=(a:number,b:number)=>(m.kind==='ellipse'?Math.hypot(a,b):a+b)/2
    const w=extent(width*c,height*s),h=extent(width*s,height*c)
    const u=limit(dx,crop.x+w-x,crop.x+crop.width-w-x)
    const v=limit(dy,crop.y+h-y,crop.y+crop.height-h-y)
    if (Math.hypot(u,v)<1e-7) return m
    const move=(a:Point)=>({x:a.x+u,y:a.y+v})
    return {...m,from:move(m.from),to:move(m.to)}
  }
  if (handle==='rotate') {
    if (Math.hypot(p.x-x,p.y-y)*scale<2) return m
    let next=angle+Math.atan2(p.y-y,p.x-x)-Math.atan2(origin.y-y,origin.x-x)
    if (shift) next=Math.round(next*12/Math.PI)*Math.PI/12
    next=Math.atan2(Math.sin(next),Math.cos(next))
    if (Math.abs(Math.sin((next-angle)/2))<1e-8) return m
    if (!segment) return {...m,angle:next}
    const d=spin(width/2,0,next)
    return {...m,from:{x:x-d.x,y:y-d.y},to:{x:x+d.x,y:y+d.y}}
  }
  if (handle==='from'||handle==='to') {
    const fixed=handle==='from'?m.to:m.from
    const point=m[handle]
    const end={x:point.x+limit(dx,crop.x-point.x,crop.x+crop.width-point.x),
      y:point.y+limit(dy,crop.y-point.y,crop.y+crop.height-point.y)}
    if (Math.hypot(end.x-fixed.x,end.y-fixed.y)<Math.min(min,width) ||
        (end.x===m[handle].x && end.y===m[handle].y)) return m
    return {...m,[handle]:end}
  }

  // Project the pointer displacement onto the rotated local axes. Moving
  // the centre by half the size change keeps the opposite grip stationary.
  const sx=handle.includes('e')?1:handle.includes('w')?-1:0
  const sy=handle.includes('s')?1:handle.includes('n')?-1:0
  const delta=spin(dx,dy,-angle)
  let w=sx?Math.max(min,width+sx*delta.x):width
  let h=sy?Math.max(min,height+sy*delta.y):height
  if (shift && sx && sy && width && height) {
    const ratio=Math.max(min/width,min/height,(w*width+h*height)/(width*width+height*height))
    w=width*ratio
    h=height*ratio
  }
  // Follow the drag to the first crop edge. A free corner can then
  // continue along either local axis. Shift must keep a single ratio.
  const box={x,y,width,height}
  function resize(dw:number,dh:number) {
    if (Math.abs(dw)+Math.abs(dh)<1e-7) return
    let fraction=1
    for (const i of [-1,1]) for (const j of [-1,1]) {
      const corner=spin(i*box.width/2,j*box.height/2,angle)
      const movement=spin((sx+i)*dw/2,(sy+j)*dh/2,angle)
      const a=box.x+corner.x-crop.x,b=box.y+corner.y-crop.y
      if (Math.abs(movement.x)>1e-9) fraction=Math.min(fraction,limit(movement.x,-a,crop.width-a)/movement.x)
      if (Math.abs(movement.y)>1e-9) fraction=Math.min(fraction,limit(movement.y,-b,crop.height-b)/movement.y)
    }
    const offset=spin(sx*dw/2,sy*dh/2,angle)
    box.x+=offset.x*fraction
    box.y+=offset.y*fraction
    box.width+=dw*fraction
    box.height+=dh*fraction
  }
  resize(w-width,h-height)
  if (!shift && sx && sy) {
    // On a slanted edge, shrinking either dimension can free space for
    // the other. Finish that inward motion before applying outward drag.
    resize(Math.min(0,w-box.width),Math.min(0,h-box.height))
    resize(w-box.width,0)
    resize(0,h-box.height)
  }
  if (Math.abs(box.width-width)+Math.abs(box.height-height)<1e-7) return m
  return {...m,from:{x:box.x-box.width/2,y:box.y-box.height/2},
    to:{x:box.x+box.width/2,y:box.y+box.height/2}}
}

// Prefer a grip outside the box. If it fills the view, place the grip
// inside along a local axis, clear of both the resize handles and toolbar.
export function rotationGrip(box:Rect & {angle:number}, view:{width:number,height:number},
  barTop:number,barHeight:number) {
  const {x,y,width,height,angle}=box
  const room=(p:number,d:number,size:number)=>Math.abs(d)<1e-9?Infinity:((d>0?size-14:14)-p)/d
  for (const inset of [false,true]) {
    for (const side of [0,2,1,3]) {
      const direction=spin(0,-1,angle+side*Math.PI/2)
      const edge=(side%2?width:height)/2
      const available=Math.min(room(x,direction.x,view.width),room(y,direction.y,view.height))
      const radius=inset?Math.min(edge-30,available):edge+30
      if (radius<20 || radius>available) continue
      const u=x+radius*direction.x,v=y+radius*direction.y
      if (u<14-1e-7 || u>view.width-14+1e-7 || v<14-1e-7 || v>view.height-14+1e-7) continue
      if (v+15>=barTop && v-15<=barTop+barHeight) continue
      return {turn:side*Math.PI/2,radius,inset}
    }
  }
  // A tiny shape in a corner may have no usable side midpoint.
  const inward=(p:number,size:number)=>Math.max(14,Math.min(size-14,p+(p<size/2?36:-36)))-p
  const dx=inward(x,view.width)
  let dy=inward(y,view.height)
  if (y+dy+15>=barTop && y+dy-15<=barTop+barHeight) {
    dy=(barTop<view.height/2?barTop+barHeight+16:barTop-16)-y
  }
  return {turn:Math.atan2(dx,-dy)-angle,radius:Math.hypot(dx,dy),inset:false}
}
