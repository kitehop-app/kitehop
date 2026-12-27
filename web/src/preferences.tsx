import {useState} from 'react'
import {setPreference, type Preferences, type Status} from './api'
import {Icon} from './art'
import {Modal} from './dialog'
import {describe, useT} from './language'
import {useLifetime} from './live'

type Field = keyof Preferences
interface Option<K extends Field> {
  value: Preferences[K]
  label: string
  example?: string
}

function useChoices(systemZh: boolean) {
  const t = useT()
  const system = t('Follow system','跟随系统')
  const current = systemZh ? '简体中文' : 'English'
  return {
    language: {
      title: t('Language / 语言','语言 / Language'),
      options: [
        {value:'system', label:system, example:current},
        {value:'zh', label:'简体中文'},
        {value:'en', label:'English'},
      ],
    },
    preview: {
      title: t('Notification preview','通知预览'),
      options: [
        {value:'private', label:t('Private','隐私'), example:t('New message','有新消息')},
        {value:'source', label:t('Source only','仅来源'), example:t('New message from MacBook Pro','来自 MacBook Pro 的新消息')},
        {value:'full', label:t('Full preview','完整预览'), example:t('MacBook Pro: Bring your camera tomorrow.','MacBook Pro：明天记得带相机。')},
      ],
    },
  } satisfies {[K in Field]: {title:string, options:Option<K>[]}}
}

export function PreferenceButtons({status,systemZh,open}: {status?:Status,systemZh:boolean,open:(field:Field)=>void}) {
  const t = useT()
  const choices = useChoices(systemZh)
  const values = status?.preferences
  return <div className="sidebar-foot">
    {(['preview','language'] as const).map(field=>{
      const {title,options} = choices[field]
      const selected = options.find(o=>o.value===values?.[field])
      return <button key={field} className={field} disabled={!values} aria-haspopup="dialog" onClick={()=>open(field)}>
        <Icon name={field==='language'?'globe':'bell'} size={17}/>
        <span>{title}
          {selected && <small>{selected.label}{selected.value==='system' && ' · '+selected.example}</small>}
        </span>
        <Icon name="next" size={15}/>
      </button>
    })}
    {status && !values && <p>{t('Update and restart the KiteHop service to change these settings.','请更新并重启 KiteHop 后台服务以修改这些设置。')}</p>}
  </div>
}

export function PreferenceDialog({field,preferences,systemZh,close}: {
  field:Field, preferences:Preferences, systemZh:boolean, close:()=>void
}) {
  const t = useT()
  const life = useLifetime()
  const [error,setError] = useState<unknown>()
  const [working,setWorking] = useState(false)
  const {title,options} = useChoices(systemZh)[field]
  async function choose(value: Preferences[Field]) {
    const signal = life.current
    if (!signal || signal.aborted || working) return
    // The check mark may lag a previous save or a change in another window.
    // Always submit an explicit choice, including a return to private mode.
    setWorking(true)
    setError(null)
    try {
      await setPreference(field,value,signal)
      if (!signal.aborted) close()
    } catch (err) {
      if (signal.aborted) return
      setError(err)
      setWorking(false)
    }
  }
  return <Modal title={title} close={close}>
    {field === 'preview' && <p className="preview-hint">{t(
      'Enable notifications from the desktop tray. Full previews may show message text on the lock screen.',
      '请在托盘中开启通知。完整预览可能在锁屏时显示消息正文。'
    )}</p>}
    <div className="preference-options" aria-busy={working}>
      {options.map(({value,label,example})=>{
        const selected = value === preferences[field]
        return <button key={value} data-value={value} disabled={working} aria-pressed={selected}
          aria-label={label} aria-describedby={example?'example-'+value:undefined} onClick={()=>void choose(value)}>
          <span>{label}{example && <small id={'example-'+value}>{example}</small>}</span>
          {selected && <Icon name="check"/>}
        </button>
      })}
    </div>
    {working && <p role="status">{t('Saving…','正在保存…')}</p>}
    {!!error && <p role="alert">{describe(error,t)}</p>}
  </Modal>
}
