import {useEffect, useLayoutEffect, useRef, useState, type PointerEvent} from 'react'
import {between, clamp, fit, fontFace, fontSize, highlight, hitMark, initial, inside, paint, rasterSize, record, step, toPNG, validRect, windowAt,
  type Mark, type Point, type Rect, type Tool} from './model'
import {CommandButton, palette, tools, type Output} from './tools'
import {editMark, geometric, type Edit, type Handle} from './transform'
import {Handles} from './Handles'
import './editor.css'

type Props = {
  image:HTMLImageElement
  windows:Rect[]
  zh:boolean
  canAttach:boolean
  onCancel:()=>void
  onFinish:(action:Output,render:()=>Promise<Blob>)=>Promise<void>
}
type Gesture = {id:number, origin:Point, anchor:Point, resize:boolean, mark?:Mark, edit?:Edit}

const corners = ['nw','ne','se','sw']

// The bitmap belongs to the caller. Keep preview rasters small even on an
// 8K monitor, and encode the original pixels only for an explicit action.
function raster(canvas:HTMLCanvasElement, w:number, h:number, max:number) {
  const {width,height} = rasterSize(w,h,max)
  if (canvas.width!==width || canvas.height!==height) {
    canvas.width = width
    canvas.height = height
  }
  const c = canvas.getContext('2d')
  if (!c) throw new Error('canvas')
  c.setTransform(width/w,0,0,height/h,0,0)
  c.clearRect(0,0,w,h)
  return c
}

export function Editor(props:Props) {
  const source = props.image.currentSrc || props.image.src
  const [frame,setFrame] = useState({image:props.image,source,key:0})
  if (frame.image!==props.image || frame.source!==source) {
    setFrame({image:props.image,source,key:frame.key+1})
    return null
  }
  return <Session key={frame.key} {...props}/>
}

function Session({image,windows,zh,canAttach,onCancel,onFinish}:Props) {
  const root = useRef<HTMLDivElement>(null)
  const base = useRef<HTMLCanvasElement>(null)
  const ink = useRef<HTMLCanvasElement>(null)
  const toolbar = useRef<HTMLDivElement>(null)
  const gesture = useRef<Gesture | undefined>(undefined)
  const alive = useRef(true)
  const writing = useRef(false)
  const [view,setView] = useState({width:0,height:0})
  const [history,setHistory] = useState(initial)
  const [hover,setHover] = useState<Rect>()
  const [area,setArea] = useState<Rect>()
  const [mark,setMark] = useState<Mark>()
  const [editPreview,setPreview] = useState<{mark:Mark,rotationStart?:Mark}>()
  const preview=editPreview?.mark
  const [overEdge,setOverEdge] = useState(false)
  const [text,setText] = useState<Mark>()
  const [tool,setTool] = useState<Tool>('select')
  const [active,setActive] = useState(-1)
  const [color,setColor] = useState(palette[0][0])
  const [pinned,setPinned] = useState<'top'|'bottom'>()
  const [barHeight,setBarHeight] = useState(50)
  const [pending,setPending] = useState(false)
  const [failed,setFailed] = useState(false)
  const [rasterError,setRasterError] = useState(false)
  const {crop,marks} = history.present
  const w = image.naturalWidth, h = image.naturalHeight
  const screen = {x:0,y:0,width:w,height:h}
  const validImage = image.complete && validRect(screen)
  const layout = fit(view,w,h)
  const unavailable = !validImage || !layout || rasterError
  const {x:dx,y:dy,scale} = layout ?? {x:0,y:0,scale:1}
  const selected = area ?? crop ?? hover ?? screen
  const cssBox = (r:Rect) => ({left:dx+r.x*scale,top:dy+r.y*scale,width:r.width*scale,height:r.height*scale})
  const choice = preview ?? marks[active]
  const showBar = unavailable || (!area && !mark && !preview)

  useLayoutEffect(() => {
    const el = root.current!
    const measure = () => {
      const {width,height} = el.getBoundingClientRect()
      if (gesture.current) resetGesture()
      setView({width,height})
    }
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    measure()
    el.focus({preventScroll:true})
    return () => observer.disconnect()
  },[])

  useLayoutEffect(() => {
    const bar = toolbar.current
    if (!bar) return
    const measure = () => setBarHeight(bar.offsetHeight)
    const observer = new ResizeObserver(measure)
    observer.observe(bar)
    measure()
    return () => observer.disconnect()
  },[showBar])

  useLayoutEffect(() => {
    alive.current = true
    const canvas = base.current!, overlay = ink.current!
    const lost = () => setRasterError(true)
    canvas.addEventListener('contextlost',lost)
    overlay.addEventListener('contextlost',lost)
    if (validImage) {
      try {
        raster(canvas,w,h,16_000_000).drawImage(image,0,0,w,h)
      } catch { lost() }
    }
    return () => {
      alive.current = false
      canvas.removeEventListener('contextlost',lost)
      overlay.removeEventListener('contextlost',lost)
      canvas.width = canvas.height = overlay.width = overlay.height = 0
    }
  },[image,w,h,validImage])

  useLayoutEffect(() => {
    if (unavailable) return
    try {
      const c = raster(ink.current!,w,h,8_000_000)
      if (!crop) return
      c.save()
      c.beginPath()
      const clip = area ?? crop
      c.rect(clip.x,clip.y,clip.width,clip.height)
      c.clip()
      paint(c,preview?marks.map((m,i)=>i===active?preview:m):marks)
      if (mark) paint(c,[mark])
      if (choice && !geometric(choice.kind)) highlight(c,choice,scale)
      c.restore()
    } catch { setRasterError(true) }
  },[w,h,crop,area,marks,mark,choice,preview,active,scale,unavailable])

  function choose(r:Rect) {
    if (!validRect(r)) return
    commitText()
    setHistory(h=>record(h,{crop:r,marks:h.present.marks}))
    setActive(-1)
    setOverEdge(false)
    setPinned(undefined)
  }

  function add(m:Mark) {
    setHistory(h=>record(h,{crop:h.present.crop,marks:[...h.present.marks,m]}))
    setActive(-1)
  }

  function commitText() {
    if (text) setText(undefined)
    if (!text?.text?.trim()) return marks
    add(text)
    return [...marks,text]
  }

  function recolor(next:string) {
    setColor(next)
    if (text) setText({...text,color:next})
    else if (choice && choice.color!==next) {
      const updated = marks.slice()
      updated[active] = {...choice,color:next}
      setHistory(record(history,{crop,marks:updated}))
    }
  }

  function remove() {
    if (!choice) return
    setHistory(record(history,{crop,marks:marks.filter((_,i)=>i!==active)}))
    setActive(-1)
    setOverEdge(false)
  }

  function navigate(redo:boolean) {
    commitText()
    setHistory(h=>step(h,redo))
    setActive(-1)
    setOverEdge(false)
    setHover(undefined)
    if (!geometric(tool)) setTool('select')
  }

  function cancel() {
    if (!alive.current) return
    // The host cancels the entire session, including native save requests
    // already in progress. Never deliver a PNG that finishes after cancel.
    alive.current = false
    onCancel()
  }

  async function finish(action:Output) {
    if (!crop || gesture.current || !alive.current || writing.current || unavailable) return
    writing.current = true
    setPending(true)
    setFailed(false)
    try {
      // WebKit requires clipboard.write in the original click or key event.
      await onFinish(action,()=>toPNG(image,crop,commitText()))
    } catch {
      if (alive.current) setFailed(true)
    } finally {
      writing.current = false
      if (alive.current) setPending(false)
    }
  }

  useEffect(() => {
    function key(e:KeyboardEvent) {
      if (e.isComposing || e.keyCode===229) return
      const k = e.key.toLowerCase(), mod = e.metaKey || e.ctrlKey
      if (k==='escape' && gesture.current?.edit) resetGesture()
      else if (k==='escape') cancel()
      else if (pending || unavailable || text || gesture.current) return
      else if (mod && (k==='z' || k==='y')) navigate(k==='y' || e.shiftKey)
      else if (mod && k==='c' && crop) void finish('copy')
      else if (k==='delete' || k==='backspace') remove()
      else if (!mod && k==='f') choose(screen)
      else if (k==='enter' && !(e.target instanceof HTMLButtonElement && toolbar.current?.contains(e.target))) {
        if (crop) void finish('copy')
        else choose(selected)
      } else return
      e.preventDefault()
      e.stopPropagation()
    }
    window.addEventListener('keydown',key,true)
    return () => window.removeEventListener('keydown',key,true)
  })

  function pixel(e:PointerEvent<HTMLDivElement>) {
    const box = e.currentTarget.getBoundingClientRect()
    return {x:(e.clientX-box.left-dx)/scale,y:(e.clientY-box.top-dy)/scale}
  }
  function point(e:PointerEvent<HTMLDivElement>) {
    const p = pixel(e)
    return clamp({x:Math.round(p.x),y:Math.round(p.y)},screen)
  }
  function pick(p:Point) {
    if (!crop || !inside(crop,p) || (tool!=='select' && !geometric(tool))) return -1
    const c=ink.current?.getContext('2d')
    return c ? hitMark(c,marks,p,5/scale,tool) : -1
  }
  function begin(e:PointerEvent<HTMLDivElement>) {
    if (e.button!==0 || !e.isPrimary || gesture.current || pending || unavailable) return
    if (text) { commitText(); return }
    const p = point(e)
    const {corner,handle} = (e.target as HTMLElement).dataset
    const raw = pixel(e)
    if (!corner && !handle && !inside(screen,raw)) return
    const g:Gesture = {id:e.pointerId,origin:p,anchor:p,resize:false}
    setFailed(false)
    setOverEdge(false)
    const index=handle?active:corner?-1:pick(raw)
    if (index>=0) {
      const source=marks[index]
      setActive(index)
      setColor(source.color)
      if (!geometric(source.kind)) return
      g.origin=raw
      g.edit={index,source,handle:(handle as Handle) || 'move'}
    } else if (crop && corner) {
      g.anchor = {x:crop.x+(corner.includes('w')?crop.width:0),y:crop.y+(corner.includes('n')?crop.height:0)}
      g.resize = true
    } else if (crop && inside(crop,raw)) {
      if (tool!=='select') {
        const m:Mark = {kind:tool, from:p, to:p, color, weight:Math.max(1,Math.round(3/scale))}
        if (tool==='text') {
          // The subsequent mouse down would otherwise blur the new field
          // immediately after React focuses it.
          e.preventDefault()
          const height = Math.ceil(fontSize(m)*1.2)
          m.from = {
            x:Math.max(crop.x, Math.min(p.x,crop.x+crop.width-3*height)),
            y:Math.max(crop.y, Math.min(p.y,crop.y+crop.height-height)),
          }
          setText(m)
          setActive(-1)
          return
        }
        if (tool==='pen') m.points = []
        g.mark = m
      }
    }
    if (!g.edit) setActive(-1)
    gesture.current = g
    e.currentTarget.setPointerCapture(e.pointerId)
  }

  function update(g:Gesture,p:Point) {
    if (g.mark && crop) {
      const to = clamp(p,crop)
      if (g.mark.points && g.mark.points.length<12000) {
        const last = g.mark.points.at(-1) ?? g.origin
        if (Math.hypot(last.x-to.x,last.y-to.y)*scale>=1) g.mark.points.push(to)
      }
      return {mark:{...g.mark,to}}
    }
    const moved = Math.hypot(g.origin.x-p.x,g.origin.y-p.y)*scale >= 3
    if (moved || g.resize) return {area:between(g.anchor,p)}
    return {}
  }

  function move(e:PointerEvent<HTMLDivElement>) {
    const g = gesture.current
    if (!g) {
      if (unavailable || pending) return
      const p=pixel(e)
      if (!crop) setHover(inside(screen,p)?windowAt(p,windows,screen):undefined)
      else {
        const index=pick(p)
        setOverEdge(index>=0 && geometric(marks[index].kind))
      }
      return
    }
    if (e.pointerId!==g.id) return
    if (g.edit && crop) {
      const result=editMark(g.edit,g.origin,pixel(e),crop,scale,e.shiftKey)
      setPreview(result===g.edit.source?undefined:{
        mark:result,rotationStart:g.edit.handle==='rotate'?g.edit.source:undefined
      })
      return
    }
    const next = update(g,point(e))
    setArea(next.area)
    setMark(next.mark)
  }

  function resetGesture() {
    gesture.current = undefined
    setPreview(undefined)
    setOverEdge(false)
    setArea(undefined)
    setMark(undefined)
  }

  useEffect(()=>{
    window.addEventListener('blur',resetGesture)
    return ()=>window.removeEventListener('blur',resetGesture)
  },[])

  function stop(e:PointerEvent<HTMLDivElement>) {
    if (gesture.current?.id===e.pointerId) resetGesture()
  }

  function end(e:PointerEvent<HTMLDivElement>) {
    const g = gesture.current
    if (!g || e.pointerId!==g.id) return
    if (g.edit && crop) {
      const {index,source}=g.edit
      const result=editMark(g.edit,g.origin,pixel(e),crop,scale,e.shiftKey)
      stop(e)
      if (result!==source && marks[index]===source) {
        const updated=marks.slice()
        updated[index]=result
        setHistory(record(history,{crop,marks:updated}))
      }
      return
    }
    const next = update(g,point(e))
    stop(e)
    if (next.mark) {
      const {from,to,points} = next.mark
      if (from.x!==to.x || from.y!==to.y || points?.length) add(next.mark)
    } else if (next.area) choose(next.area)
    else if (!crop || !inside(crop,g.origin)) choose(windowAt(g.origin,windows,screen))
  }

  const room = barHeight+22
  const below = dy+(selected.y+selected.height)*scale
  const above = dy+selected.y*scale
  const dock = pinned==='top' ? {top:14} : pinned==='bottom' || !crop ? {bottom:14} :
    view.height-below>=room ? {top:below+12} : above>=room ? {bottom:view.height-above+12} : {bottom:14}

  return <div ref={root} className="kh-shot" role="group" tabIndex={-1} aria-label={zh?'截图':'Screenshot'}
    onContextMenu={e=>e.preventDefault()}>
    <div className={preview?'shot-surface editing':'shot-surface'} style={{cursor:overEdge?'move':undefined}}
      onPointerLeave={()=>setOverEdge(false)} data-tool={crop ? tool : 'select'}
      onPointerDown={begin} onPointerMove={move} onPointerUp={end}
      onPointerCancel={stop} onLostPointerCapture={stop}>
      <canvas ref={base} style={cssBox(screen)}/>
      <canvas ref={ink} style={cssBox(screen)}/>
      {!unavailable && <div className="shot-frame" style={cssBox(selected)}>
        {crop && corners.map(c=><i key={c} data-corner={c}/>)}
      </div>}
      {!unavailable && choice && geometric(choice.kind) &&
        <Handles mark={choice} rotationStart={editPreview?.rotationStart} editing={!!preview}
          scale={scale} origin={{x:dx,y:dy}} view={view} zh={zh}
          barHeight={barHeight} barTop={dock.top ?? view.height-(dock.bottom??0)-barHeight}/>}
      {!unavailable && <div className="shot-dimensions" style={{
        left:Math.max(8,Math.min(view.width-142,dx+selected.x*scale+6)),
        top:Math.max(8,Math.min(view.height-35,above>35?above-32:above+8))
      }}>{selected.width} × {selected.height}</div>}
    </div>

    {text && crop && !unavailable && <div className="shot-writing" style={cssBox(crop)}>
      <input autoFocus disabled={pending} value={text.text ?? ''} maxLength={500}
        placeholder={zh?'输入文字':'Type here'} aria-label={zh?'标注文字':'Annotation text'}
        style={{left:(text.from.x-crop.x)*scale, top:(text.from.y-crop.y)*scale, fontFamily:fontFace,
          fontSize:fontSize(text)*scale,color:text.color,width:(crop.x+crop.width-text.from.x)*scale}}
        onChange={e=>setText({...text,text:e.target.value})} onBlur={commitText}
        onKeyDown={e=>{
          if (e.key==='Enter' && !e.nativeEvent.isComposing && e.keyCode!==229) {
            e.preventDefault()
            e.currentTarget.blur()
          }
        }}/>
    </div>}

    {showBar && <div className="shot-dock" style={dock} ref={toolbar}>
      {failed && <div role="alert">{zh?'操作未完成，可重试或选择其他方式。':'Couldn’t finish. Retry or choose another action.'}</div>}
      {unavailable ? <div className="shot-bar">
        {zh?'无法显示截图。':'Couldn’t display the screenshot.'}
        <CommandButton name="cancel" label zh={zh} run={cancel}/>
      </div> : !crop ? <div className="shot-bar shot-hint">
        <span>{zh?'点选窗口，或拖动框选':'Click a window or drag to select'}</span>
        <CommandButton name="screen" label zh={zh} run={()=>choose(screen)}/>
        <CommandButton name="cancel" zh={zh} run={cancel}/>
      </div> : <div className="shot-bar" role="toolbar" aria-label={zh?'标注和导出':'Annotate and export'}
        onMouseDown={e=>{
          e.preventDefault()
          if(!text)root.current?.focus({preventScroll:true})
        }}>
        <div className="shot-group">
          {tools.map(k=><CommandButton key={k} name={k} zh={zh} active={tool===k} disabled={pending}
            run={()=>{ commitText(); setTool(k); setOverEdge(false); setActive(-1) }}/>)}
        </div>
        <div className="shot-group shot-colors">
          {palette.map(([value,cn,en])=><button type="button" key={value} title={zh?cn:en} aria-label={zh?cn:en}
            disabled={pending} aria-pressed={value===color} onMouseDown={e=>e.preventDefault()} onClick={()=>recolor(value)}>
            <i style={{background:value}}/>
          </button>)}
        </div>
        <div className="shot-group">
          <CommandButton zh={zh} name="undo" disabled={pending || !history.past.length} run={()=>navigate(false)}/>
          <CommandButton zh={zh} name="redo" disabled={pending || !!text || !history.future.length} run={()=>navigate(true)}/>
          <CommandButton zh={zh} name="remove" disabled={pending || !choice} run={remove}/>
          <CommandButton zh={zh} name="dock" run={()=>setPinned((toolbar.current?.offsetTop ?? 0) < view.height/2 ? 'bottom':'top')}/>
        </div>
        <div className="shot-group shot-actions">
          {(['copy','save','attach'] as const).filter(k=>k!=='attach'||canAttach).map(k=>
            <CommandButton key={k} name={k} label zh={zh} disabled={pending} run={()=>void finish(k)}/>)}
          <CommandButton zh={zh} name="cancel" run={cancel}/>
        </div>
      </div>}
      {crop&&!unavailable&&!pending&&!text&&geometric(tool)&&
        <span className="shot-tip">{choice
          ? choice.kind==='line'||choice.kind==='arrow'
            ? zh?'拖动线身移动 · 拖动端点调整方向和长度':'Drag to move · Drag an endpoint to adjust length and direction'
            : zh?'拖动边缘移动 · 拖动圆点缩放 · 拖动旋转柄旋转':'Drag an edge to move · Drag a handle to resize or rotate'
          : zh?'拖动画图，点选轮廓可再次调整':'Drag to draw · Click an outline to edit'}</span>}
    </div>}
  </div>
}
