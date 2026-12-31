import type {Tool} from './model'

export type Output = 'copy'|'save'|'attach'
export type Command = Tool | Output | 'cancel' | 'undo' | 'redo' | 'remove' | 'screen' | 'dock'

const commands:Record<Command, [string,string,string]> = {
  select:['调整选区或选中标注','Select area or annotation','M4 9V4h5m6 0h5v5M4 15v5h5m2-9 10 4-4 2-2 4z'],
  pen:['画笔','Freehand','m15 5 4 4m-16 12 5-1L21 7a2 2 0 0 0 0-3l-1-1a2 2 0 0 0-3 0L4 16z'],
  line:['直线','Line','M4 20 20 4'],
  arrow:['箭头','Arrow','M4 20 20 4M9 4h11v11'],
  rect:['矩形','Rectangle','M3 5h18v14H3z'],
  ellipse:['椭圆','Ellipse','M21 12a9 8 0 1 1-18 0 9 8 0 1 1 18 0'],
  text:['文字','Text','M5 8V4h14v4M12 4v16M8 20h8'],
  undo:['撤销','Undo','M8 5 3 10l5 5M3 10h11a6 6 0 0 1 6 6v2'],
  redo:['重做','Redo','m16 5 5 5-5 5m5-5H10a6 6 0 0 0-6 6v2'],
  remove:['删除标注','Delete annotation','M3 6h18M9 3h6M6 6l1 15h10l1-15M10 10v7m4-7v7'],
  screen:['全屏','Full screen','M8 4H4v4m12-4h4v4m0 8v4h-4m-8 0H4v-4'],
  cancel:['取消','Cancel','M6 6l12 12M18 6 6 18'],
  copy:['复制','Copy','M9 9h11v12H9zM5 16H3V3h11v2'],
  save:['另存为','Save as','M12 3v12m-5-5 5 5 5-5M4 15v5h16v-5'],
  attach:['添加到消息','Add to message','M4 4h16a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H9l-6 4V5a1 1 0 0 1 1-1m5 7h6m-3-3v6'],
  dock:['移动工具栏','Move toolbar','M4 4h16v4H4zm4 12 4 4 4-4m-4 4v-8'],
}

export const tools:Tool[] = ['select','pen','line','arrow','rect','ellipse','text']
export const palette = [
  ['#ff526b','红色','Red'],['#ffbd42','琥珀色','Amber'],['#24bdff','蓝色','Blue'],
  ['#a98aff','紫色','Purple'],['#ffffff','白色','White'],['#171c2a','黑色','Black'],
]

type ButtonProps = {
  name:Command
  zh:boolean
  active?:boolean
  disabled?:boolean
  label?:boolean
  run:()=>void
}

export function CommandButton({name,zh,active,disabled,label,run}:ButtonProps) {
  const title = commands[name][zh ? 0 : 1]
  const key=name==='cancel'?'Esc':name==='screen'?'F':name==='copy'?'↵':undefined
  return <button type="button" data-command={name} title={key?title+' · '+key:title} aria-label={title}
    aria-pressed={active} disabled={disabled} onClick={run}>
    <svg width="19" height="19" viewBox="0 0 24 24" fill="none" stroke="currentColor"
      strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d={commands[name][2]}/>
    </svg>
    {label && <span>{title}</span>}
    {key&&<kbd aria-hidden="true">{key}</kbd>}
  </button>
}
