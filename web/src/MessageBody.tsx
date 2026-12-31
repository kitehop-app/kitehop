import {createContext,createElement,Fragment,useContext,useLayoutEffect,useRef,type ReactNode} from 'react'
import type {Token,Tokens} from 'marked'
import {webURL} from './api'
import {equationMacros,messageTokens,type Equation,type MessageToken} from './formatting'

type Render=typeof import('katex').render
let cachedRender:Render|undefined

function Formula({value:{raw,tex,display}}:{value:Equation}) {
  const host=useRef<HTMLSpanElement>(null)
  useLayoutEffect(()=>{
    const target=host.current!
    let live=true
    function show(render:Render){
      if(!live)return
      const box=document.createElement('span')
      let refused=false
      try{
        render(tex,box,{displayMode:display,output:'mathml',throwOnError:true,macros:equationMacros(),
          trust:()=>{refused=true;return false},strict:'ignore',maxExpand:128,maxSize:12})
      }catch{return} // Malformed TeX stays readable as source.
      const math=box.querySelector('math')
      if(refused||!math)return
      // Native selection must not include a second, hidden copy of the TeX.
      math.querySelector('annotation')?.remove()
      target.replaceChildren(math)
    }
    // Remounted virtual rows can be measured in their final layout.
    target.textContent=raw
    if(cachedRender)show(cachedRender)
    else void import('katex').then(({render})=>{
      cachedRender=render
      show(render)
    },()=>{/* Keep the source if the local chunk is unavailable. */})
    return ()=>{live=false}
  },[raw,tex,display])
  return <span className={display?'formula display':'formula'} dir="ltr" ref={host}/>
}

function cells(row:Tokens.TableCell[],tag:'th'|'td') {
  return row.map((cell,i)=>createElement(tag,{key:i,style:{textAlign:cell.align||'start'}},nodes(cell.tokens)))
}

const OpenLink=createContext<(url:string)=>void>(()=>{})

// No navigable href in the app webview. Keep selection native, including
// when a drag starts and ends inside a single wrapped URL.
function WebLink({url,children}:{url:string,children:ReactNode}) {
  const open=useContext(OpenLink)
  const press=useRef<{x:number,y:number}|null>(null)
  return <span className="link" role="link" tabIndex={0} title={url}
    onPointerDown={e=>{press.current={x:e.clientX,y:e.clientY}}}
    onPointerMove={e=>{
      const start=press.current
      if(start&&Math.hypot(e.clientX-start.x,e.clientY-start.y)>4)press.current=null
    }}
    onPointerCancel={()=>{press.current=null}}
    onClick={e=>{
      const start=press.current
      press.current=null
      if(e.button!==0||e.detail>1)return
      if(e.detail&&(!start||Math.hypot(e.clientX-start.x,e.clientY-start.y)>4||window.getSelection()?.isCollapsed===false))return
      open(url)
    }}
    onKeyDown={e=>{
      if(e.key!=='Enter'||e.nativeEvent.isComposing||e.repeat)return
      e.preventDefault()
      open(url)
    }}>{children}</span>
}

// The lexer can emit another autolink inside a Markdown label. Do not
// turn one click into two navigations or make embedded media actionable.
function plainLabel(tokens:Token[]):boolean {
  return tokens.every(t=>t.type!=='link'&&t.type!=='image'&&t.type!=='html'&&
    (!('tokens' in t)||!t.tokens||plainLabel(t.tokens)))
}

// Pair only lexer-recognized tags within one inline run. Record ranges
// by link index so nested tags never require rescanning their contents.
function literalLinks(tokens:Token[]){
  const starts=new Map<string,number[]>(),ends:number[]=[],links:Token[]=[]
  function visit(items:Token[]){
    for(const t of items){
      if(t.type==='html'&&!t.block){
        const tag=/^<(\/?)([a-z][\w-]*)/i.exec(t.raw)
        // A final slash can be part of an unquoted attribute value.
        if(!tag||(t.raw.endsWith('/>')&&!/=\s*[^\s"'`=<>]+\/>$/.test(t.raw)))continue
        const name=tag[2].toLowerCase()
        if(tag[1]){
          const start=starts.get(name)?.pop()
          if(start!==undefined)ends[start]=links.length
        }else{
          if(!starts.has(name))starts.set(name,[])
          starts.get(name)!.push(links.length)
        }
      }else if(t.type==='strong'||t.type==='em'||t.type==='del'||t.type==='link'||t.type==='image'){
        if(t.type==='link')links.push(t)
        if(t.tokens)visit(t.tokens)
      }
    }
  }
  visit(tokens)
  let end=0
  return new Set(links.filter((_,i)=>{
    end=Math.max(end,ends[i]??0)
    return i<end
  }))
}

// Keep paired brackets in the URL and leave trailing prose outside it.
function bareEnd(text:string){
  const left='([{（【《〔〈［｛「『“‘',right=')]}）】》〕〉］｝」』”’',stack:string[]=[]
  let end=0
  for(let i=0;i<text.length;i++){
    const c=text[i],opening=left.indexOf(c)
    if(opening>=0)stack.push(right[opening])
    else if(stack.at(-1)===c)stack.pop()
    else if(right.includes(c)||/[。！？、，；：….,!?;:]/.test(c))continue
    end=i+1
  }
  return end
}

function node(token:MessageToken,literal:Set<Token>):ReactNode {
  switch(token.type){
    case 'text':return token.tokens?nodes(token.tokens):token.text
    case 'escape':return token.text
    case 'br':return <br/>
    case 'space':return null
    case 'hr':return <hr/>
    case 'equation':return <Formula value={token}/>
    case 'paragraph':return <p>{nodes(token.tokens)}</p>
    case 'heading':return createElement('h'+token.depth,null,nodes(token.tokens))
    case 'strong':return <strong>{nodes(token.tokens,literal)}</strong>
    case 'em':return <em>{nodes(token.tokens,literal)}</em>
    case 'del':return <del>{nodes(token.tokens,literal)}</del>
    case 'blockquote':return <blockquote>{nodes(token.tokens)}</blockquote>
    case 'codespan':return <code>{token.text}</code>
    case 'code':return <pre dir="ltr"><code>{token.text}</code></pre>
    case 'checkbox':return token.checked?'☑ ':'☐ '
    case 'list_item':return <li>{nodes(token.tokens)}</li>
    case 'list':return token.ordered?<ol start={Number(token.start)}>{nodes(token.items)}</ol>:<ul>{nodes(token.items)}</ul>
    case 'link':{
      if(literal.has(token)||!plainLabel(token.tokens))return token.raw
      // GFM includes trailing CJK punctuation in bare URLs and assumes
      // http for www. Explicit Markdown and angle-bracket URLs are exact.
      const bare=token.autolink&&token.raw===token.text
      const end=bare?bareEnd(token.text):token.text.length
      const text=token.text.slice(0,end)
      const url=webURL(!bare?token.href:/^www\./i.test(text)?'https://'+text:text)
      if(!url)return token.raw
      const labelled=!token.autolink&&token.text!==token.href
      return <><WebLink url={url}>{labelled?<><bdi>{nodes(token.tokens)}</bdi> (<bdi dir="ltr">{url}</bdi>)</>:<bdi dir="ltr">{text}</bdi>}</WebLink>{token.text.slice(end)}</>
    }
    case 'table':return <div className="message-table"><table>
      <thead><tr>{cells(token.header,'th')}</tr></thead>
      <tbody>{token.rows.map((row,i)=><tr key={i}>{cells(row,'td')}</tr>)}</tbody>
    </table></div>
    default:return token.raw
  }
}

function nodes(tokens:Token[],literal=literalLinks(tokens)) {
  return tokens.map((token,i)=><Fragment key={i}>{node(token as MessageToken,literal)}</Fragment>)
}

export default function Formatted({text,openLink}:{text:string,openLink:(url:string)=>void}) {
  const tokens=messageTokens(text)
  return tokens&&tokens.some(t=>t.type!=='space')?<OpenLink.Provider value={openLink}>{nodes(tokens)}</OpenLink.Provider>:text
}
