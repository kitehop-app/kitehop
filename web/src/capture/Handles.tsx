import type {Mark,Point} from './model'
import {frame,rotationGrip,type Handle} from './transform'

const grips:Handle[]=['nw','n','ne','e','se','s','sw','w']
const cursors=['ew-resize','nwse-resize','ns-resize','nesw-resize']

export function Handles({mark,rotationStart,editing,scale,origin,view,barTop,barHeight,zh}:{
  mark:Mark,rotationStart?:Mark,editing:boolean,scale:number,origin:Point,view:{width:number,height:number},barTop:number,barHeight:number,zh:boolean
}) {
  const box=frame(mark)
  const x=origin.x+box.x*scale,y=origin.y+box.y*scale
  const width=Math.max(26,box.width*scale),height=box.segment?0:Math.max(26,box.height*scale)
  const turn=box.angle
  const tilt=Math.round(turn*4/Math.PI)
  const resize=zh?'拖动调整大小':'Drag to resize'
  const rotate=zh?'拖动旋转 · 按住 Shift 每次转 15°':'Drag to rotate · Shift for 15° steps'

  // Keep the chosen side attached to the pointer during a turn.
  const angle=rotationStart?frame(rotationStart).angle:turn
  const {turn:gripTurn,radius,inset}=rotationGrip({x,y,width,height,angle},view,barTop,barHeight)
  return <div className={'shot-transform'+(box.segment?' segment':'')} style={{
    left:x-width/2,top:y-height/2,width,height,transform:'rotate('+turn+'rad)'
  }}>
    {(box.segment?['from','to'] as const:grips).map((handle,i)=>{
      const sx=handle==='from'||handle.includes('w')?-1:handle==='to'||handle.includes('e')?1:0
      const sy=box.segment?0:handle.includes('n')?-1:handle.includes('s')?1:0
      if ((!sx && width<52) || (!box.segment && !sy && height<52)) return null
      const axis=box.segment?0:(i+1)%4
      return <i key={handle} title={resize} data-handle={handle} style={{
        left:(1+sx)*50+'%',top:(1+sy)*50+'%',cursor:editing?undefined:box.segment?'grab':cursors[((axis+tilt)%4+4)%4]
      }}/>
    })}
    <div className="shot-turn" style={{transform:'rotate('+gripTurn+'rad)'}}>
      <i data-handle="rotate" title={rotate} data-inset={inset||undefined} style={{top:-radius}}>
        <svg viewBox="0 0 20 20" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
          <path d="M16 9a6 6 0 1 0-1.3 5M16 4v5h-5"/>
        </svg>
      </i>
    </div>
  </div>
}
