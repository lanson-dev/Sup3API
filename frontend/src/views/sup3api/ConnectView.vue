<template>
  <Sup3APIShell wide>
    <div class="ag-page-intro"><h1>把生成能力，接入你的应用。</h1><p class="ag-lead">选择协议和输入，生成可运行的请求示例。文本、图像与三维模型，保留各自完整的输出。</p></div>
    <div class="ag-tabs" role="tablist" aria-label="API 协议"><button v-for="p in protocols" :key="p.id" role="tab" :aria-selected="protocol===p.id" @click="protocol=p.id">{{ p.label }}</button></div>
    <div class="ag-grid">
      <section class="ag-panel" aria-label="请求配置">
        <div class="ag-endpoint"><span class="ag-method">{{ nativeCreationBlocked ? '创建已禁用' : 'POST' }}</span><span>{{ endpoint }}</span></div>
        <label v-if="isAsset" class="ag-field" style="margin-top:22px"><span>接入方式</span><select v-model="accessMode" class="ag-select"><option value="unified">统一 API</option><option value="native-tripo">Tripo 原生 API</option><option value="native-meshy">Meshy 原生 API</option></select></label>
        <p v-if="isAsset && assetBillingMode==='wallet'" class="ag-notice">3D 费用使用账户 USD 钱包。仅统一 API 可创建任务；需要供应商字段时可使用 input_format + payload 封套。原生入口仍可查询历史任务。<button v-if="isNativeAPI" class="ag-button ag-button-secondary ag-button-small" @click="useNativeAPI=false">切换统一 API</button></p>
        <template v-if="isNativeAPI">
          <label class="ag-field"><span>原生操作</span><select v-model="nativeOperation" class="ag-select"><option v-for="op in nativeChoices" :key="op.id" :value="op.id">{{ op.label }}</option></select></label>
          <label class="ag-field"><span>供应商原生请求 JSON</span><textarea v-model="nativeJSON" class="ag-textarea ag-mono" style="min-height:270px" spellcheck="false" /></label>
          <p class="ag-notice">沿用官方请求与返回；前置任务须由同一密钥通过本站创建。支持范围见迁移文档。</p>
          <RouterLink class="ag-link ag-small" to="/docs/compatibility">迁移与兼容范围 ↗</RouterLink>
        </template>
        <template v-else>
        <div style="margin-top:22px" class="ag-fields">
          <label v-if="isAsset" class="ag-field"><span>操作</span><select v-model="operation" class="ag-select"><option v-for="op in operations" :key="op[0]" :value="op[0]">{{ op[1] }}</option></select></label>
          <label v-if="!isAsset || models.length" class="ag-field"><span>模型 ID</span><select v-if="isAsset" v-model="model" class="ag-select"><option v-for="m in models" :key="m">{{ m }}</option></select><input v-else v-model="model" class="ag-input" list="ag-live-models" /><datalist v-if="!isAsset" id="ag-live-models"><option v-for="m in modelSuggestions" :key="m" :value="m" /></datalist></label>
        </div>
        <p v-if="isAsset" class="ag-help">{{ assetCatalog ? '模型选项来自当前 Key 最近一次能力查询。' : '当前为离线示例模型；查询资产能力后更新选项。' }}</p>
        <p v-else class="ag-help">{{ liveModels === null ? '当前为内置模型示例。填写网关密钥后，点击「查询可用模型」查看分组允许的模型。' : liveModels.length ? '候选项来自当前 Key 的 /v1/models。请确认所选模型支持当前协议。' : '当前 Key 未返回可用模型，请检查分组与账号配置。' }}</p>
        <label v-if="needsPrompt" class="ag-field"><span>{{ operation==='retexture' && isAsset ? '纹理描述' : '提示词' }}</span><textarea v-model="prompt" class="ag-textarea" /></label>
        <label v-if="needsImage" class="ag-field"><span>{{ isAsset ? '输入图像' : '参考图像（可选）' }}</span><input v-model="image" class="ag-input" placeholder="https://…/reference.png" /><small class="ag-help">{{ protocol==='tripo' ? 'Tripo 使用公开 HTTPS 图片链接。' : '支持图片 URL 或 Base64 data URI。' }}</small></label>
        <label v-if="needsImage && protocol!=='tripo'" class="ag-field"><span>或从本地读取 PNG / JPEG</span><input type="file" accept="image/png,image/jpeg" @change="readImage" /></label>
        <div v-if="isAsset && operation==='multi_image_to_3d'"><label v-for="(view,i) in viewNames" :key="view" class="ag-field"><span>{{ protocol==='tripo' ? view : `视角 ${i+1}${i===0 ? '（必填）' : '（可选）'}` }}</span><input v-model="views[i]" class="ag-input" placeholder="https://…/view.png" /></label></div>
        <label v-if="isAsset && !isGeneration" class="ag-field"><span>{{ operation==='animate' ? '成功绑定任务的 job_id' : '来源模型 URL 或 job_id' }}</span><input v-model="source" class="ag-input" :placeholder="operation==='animate' ? 'job_…' : 'https://…/model.glb 或 job_…'" /></label>
        <label v-if="isAsset && operation==='animate'" class="ag-field"><span>动作名称 / ID（逗号分隔）</span><input v-model="animation" class="ag-input" /></label>
        <div v-if="isAsset && textureOperation" class="ag-actions"><label v-if="operation!=='retexture'" class="ag-check"><input v-model="texture" type="checkbox" />生成纹理</label><label class="ag-check"><input v-model="pbr" type="checkbox" :disabled="!texture" />PBR 材质</label></div>
        <template v-if="isAsset">
          <div v-if="textureOperation" class="ag-field"><span>交付格式（可多选）</span><div class="ag-actions"><label v-for="format in formatChoices" :key="format" class="ag-check"><input v-model="formats" type="checkbox" :value="format" />{{ format.toUpperCase() }}</label></div><button v-if="formats.some(f=>!formatChoices.includes(f))" class="ag-button ag-button-secondary" @click="formats=['glb']">改用通用 GLB 格式</button></div>
          <details class="ag-field"><summary class="ag-link">高级选项：组件与供应商扩展</summary>
          <div v-if="textureOperation" class="ag-field"><span>必须包含的组件（交付后验证）</span><div class="ag-actions"><label v-for="item in componentChoices" :key="item[0]" class="ag-check"><input v-model="requiredComponents" type="checkbox" :value="item[0]" />{{ item[1] }}</label></div></div>
          <label class="ag-field"><span>供应商扩展参数（JSON，可选）</span><textarea v-model="extensionsJSON" class="ag-textarea ag-mono" spellcheck="false" placeholder="{}" /><small class="ag-help">自动放入 extensions.{{ protocol }}，通过估价校验是否支持。</small></label>
          </details>
        </template>
        </template>
        <p v-if="formError" class="ag-notice ag-error" role="alert">{{ formError }}</p>
        <hr class="ag-divider" />
        <label class="ag-field" style="margin-top:18px"><span>Sup3API API Key</span><input v-model="apiKey" type="password" class="ag-input" autocomplete="off" placeholder="输入你的 Sup3API API Key" /></label>
        <div class="ag-actions"><button class="ag-button ag-button-secondary" :disabled="busy || !apiKey.trim()" @click="diagnose(false)">{{ isAsset ? '查询资产能力' : '查询可用模型' }}</button><button v-if="isAsset && !isNativeAPI" class="ag-button" :disabled="busy || !apiKey.trim() || !!formError" @click="diagnose(true)">校验与估价</button><button v-if="isAsset" class="ag-button ag-button-secondary" :disabled="busy || !apiKey.trim()" @click="runCheck('jobs')">读取 3D 任务</button></div>
        <p class="ag-help">仅点击后查询，不创建生成任务；密钥只保存在当前页面内存。</p>
        <p v-if="quoteBilling" class="ag-notice" role="status">预计预留 {{ money(quoteBilling.reserved) }}。估价不会冻结余额，创建任务时才预留。</p>
        <p v-if="diagnosticError" class="ag-notice ag-error" role="alert">{{ diagnosticError }}</p><CodeBlock v-if="diagnostic" :code="diagnostic" label="实际接口返回" />
      </section>
      <section aria-label="接入代码与结果">
        <div class="ag-panel"><p class="ag-mono" style="overflow-wrap:anywhere;margin:16px 0">{{ origin }}{{ endpoint }}</p><div class="ag-actions"><RouterLink class="ag-link ag-small" to="/keys">创建密钥 ↗</RouterLink><RouterLink class="ag-link ag-small" :to="'/docs/'+docId">阅读接口文档 ↗</RouterLink></div></div>
        <p class="ag-help" style="margin-top:18px">环境变量 SUP3API_BASE_URL={{ origin }}；SUP3API_API_KEY=你的服务端密钥。统一 3D 创建必需 JOB_REQUEST_ID，原生创建建议提供以防重复提交。</p>
        <div class="ag-tabs" style="margin:20px 0 0" role="tablist" aria-label="示例语言"><button v-for="lang in languages" :key="lang" role="tab" :aria-selected="language===lang" @click="language=lang">{{ lang }}</button></div>
        <CodeBlock v-if="!nativeCreationBlocked" :code="snippet" :label="language" />
        <p v-else class="ag-notice">当前 Key 的钱包模式不允许原生 POST。切换统一 API 后复制创建示例；历史任务仍使用原来的原生查询路径。</p>
        <div class="ag-panel"><h3 style="margin-top:16px">{{ isNativeAPI ? '供应商原生 JSON · 状态 · 资产 URL' : selected.output }}</h3><p class="ag-help">{{ isNativeAPI ? '创建返回供应商任务 ID；使用同一原生入口查询，保留官方状态码和响应字段。资产下载使用供应商返回的 URL，受其有效期限制。' : isAsset ? '202 返回任务 ID。轮询到 succeeded 且 delivery_status=ready 后，使用同一 Key 下载全部 artifacts。每个阶段的原生结果在 steps[].provider_result。' : '保留返回的全部内容块、工具调用、结束原因与用量。模型及上游路线决定可用的输入模态和具体输出。' }}</p><RouterLink :to="'/docs/'+(isNativeAPI ? 'compatibility' : isAsset ? 'results' : docId)" class="ag-link ag-small" style="display:inline-block;margin-top:15px">返回字段与示例 →</RouterLink></div>
        <section v-if="isAsset" class="ag-panel ag-asset-jobs" aria-label="3D 任务与费用">
          <div class="ag-actions"><h3>当前 Key 的 3D 任务</h3><RouterLink class="ag-link ag-small" to="/usage">调用记录 ↗</RouterLink><RouterLink class="ag-link ag-small" to="/dashboard">账户钱包 ↗</RouterLink></div>
          <p class="ag-help">点击「读取 3D 任务」查看统一任务；选择任务后手动刷新详情。原生任务继续使用原生路径查询。</p>
          <p v-if="taskError" class="ag-notice ag-error" role="alert">{{ taskError }}</p>
          <p v-if="jobs && !jobs.length" class="ag-help">当前 Key 暂无统一 3D 任务。</p>
          <div v-if="jobs?.length" class="ag-table-wrap"><table class="ag-table"><thead><tr><th scope="col">任务 / 模型</th><th scope="col">执行 / 交付</th><th scope="col">费用</th></tr></thead><tbody><tr v-for="job in jobs" :key="job.id"><td><button class="ag-link ag-job-link ag-mono" :disabled="busy" @click="runCheck('job',job)">{{ job.id }}</button><small>{{ job.request.provider }} · {{ job.request.model || '默认模型' }}</small></td><td>{{ job.status }}<small>{{ job.delivery_status }}</small></td><td>{{ jobCost(job) }}</td></tr></tbody></table></div>
          <article v-if="currentJob" class="ag-job-detail" aria-label="3D 任务详情">
            <div class="ag-actions"><h3>任务详情</h3><button class="ag-button ag-button-secondary ag-button-small" :disabled="busy" @click="runCheck('job',currentJob)">刷新详情</button></div>
            <p class="ag-mono ag-small">{{ currentJob.id }}</p>
            <dl class="ag-job-facts"><div><dt>模型 / 操作</dt><dd>{{ currentJob.request.model || '默认模型' }} · {{ operationLabel(currentJob.request.operation) }}</dd></div><div><dt>执行 / 交付</dt><dd>{{ currentJob.status }} · {{ currentJob.progress }}% / {{ currentJob.delivery_status }}</dd></div></dl>
            <dl v-if="currentJob.billing" class="ag-job-facts"><div><dt>钱包结算</dt><dd>{{ billingLabel(currentJob.billing.status) }}</dd></div><div><dt>{{ ['held','review'].includes(currentJob.billing.status) ? '冻结金额' : '预留金额' }}</dt><dd>{{ money(currentJob.billing.reserved) }}</dd></div><div><dt>实际扣除</dt><dd>{{ money(currentJob.billing.charged) }}</dd></div><div><dt>已退回</dt><dd>{{ money(currentJob.billing.refunded) }}</dd></div></dl>
            <p class="ag-help">{{ providerCost(currentJob) }}</p>
            <p v-if="currentJob.error?.message" class="ag-notice ag-error">{{ currentJob.error.message }}</p>
            <ul v-if="currentJob.artifacts?.length" class="ag-job-files"><li v-for="artifact in currentJob.artifacts" :key="artifact.id"><span>{{ artifact.role }} · {{ artifact.format?.toUpperCase() || '文件' }}</span><button class="ag-button ag-button-secondary ag-button-small" :disabled="busy || !artifactPath(currentJob,artifact)" @click="runCheck('artifact',currentJob,artifact)">下载 {{ artifact.id }}</button><small v-if="!artifactPath(currentJob,artifact)">尚无可用的本站下载链接</small></li></ul>
            <p v-else class="ag-help">暂无输出文件；生成成功后仍需等待交付就绪。</p>
          </article>
        </section>
      </section>
    </div>
  </Sup3APIShell>
</template>
<script setup lang="ts">
import { ref, computed, watch, onBeforeUnmount } from 'vue'
import Sup3APIShell from '@/components/sup3api/Sup3APIShell.vue'
import CodeBlock from '@/components/sup3api/CodeBlock.vue'
import { saveBlob } from '@/api/batchImage'
import { getModelsByPlatform } from '@/composables/useModelWhitelist'
import { protocols, operations, assetModels, buildRequest, curlExample, sdkExample, nativeOperations, type RequestBody, type Protocol } from '@/content/sup3api'
interface WalletBilling {
  unit: 'USD'
  status: 'estimate' | 'held' | 'review' | 'settled' | 'refunded'
  reserved: number
  charged: number
  refunded: number
}
interface AssetArtifact { id: string; url?: string; role: string; format?: string }
interface AssetJob {
  id: string
  request: { provider: string; operation: string; model?: string }
  status: string
  progress: number
  delivery_status: string
  billing?: WalletBilling
  cost?: { credits: number; kind: string }
  artifacts?: AssetArtifact[]
  error?: { message?: string }
}
type CheckKind = 'models' | 'capabilities' | 'quote' | 'jobs' | 'job' | 'artifact'
const assetCatalog = ref<Record<string, Record<string, string[]>> | null>(null)
const assetBillingMode = ref<'wallet' | 'provider_native_credits' | null>(null)
const quoteBilling = ref<WalletBilling | null>(null)
const jobs = ref<AssetJob[] | null>(null), currentJob = ref<AssetJob | null>(null), taskError = ref('')
const protocol = ref<Protocol>('responses'), operation = ref('text_to_3d'), model = ref(protocols[0]!.model)
const prompt = ref('A stylized wooden treasure chest, game-ready'), image = ref(''), source = ref(''), views = ref(['','','',''])
const animation = ref('preset:biped:walk'), texture = ref(true), pbr = ref(true)
const useNativeAPI = ref(false)
const accessMode = computed({
  get: () => useNativeAPI.value ? `native-${protocol.value}` : 'unified',
  set: (value: string) => {
    useNativeAPI.value = value !== 'unified'
    if (useNativeAPI.value) protocol.value = value === 'native-tripo' ? 'tripo' : 'meshy'
  },
})
const nativeOperation = ref('text_to_3d'), nativeJSON = ref('{}'), extensionsJSON=ref('{}')
const formats=ref<string[]>(['glb']),requiredComponents=ref<string[]>([])
const componentChoices=[['geometry','几何'],['materials','材质'],['textures','贴图']]
const formatChoices=computed(()=>protocol.value==='tripo'?['glb']:['glb','fbx','obj','stl','usdz','3mf'])
const apiKey = ref(''), busy = ref(false), diagnostic = ref(''), diagnosticError = ref(''), liveModels = ref<string[] | null>(null), fileError = ref('')
const modelSuggestions = computed(() => {
  if (liveModels.value !== null) return liveModels.value
  if (protocol.value === 'claude') return getModelsByPlatform('anthropic')
  return getModelsByPlatform('openai').filter(id => protocol.value === 'images'
    ? id.startsWith('gpt-image-')
    : id.startsWith('gpt-') && !id.startsWith('gpt-image-') && !id.includes('realtime') && !id.includes('audio-preview'))
})
const languages = ['cURL', 'JavaScript', 'Python', 'JSON'] as const, language = ref<typeof languages[number]>('cURL')
const origin = window.location.origin, viewNames = ['正面 front（必填）', '左侧 left', '背面 back', '右侧 right']
const selected = computed(() => protocols.find(p => p.id === protocol.value)!)
const isAsset = computed(() => protocol.value==='tripo' || protocol.value==='meshy'), isGeneration = computed(() => operation.value.endsWith('to_3d'))
const isNativeAPI = computed(() => isAsset.value && useNativeAPI.value)
const nativeCreationBlocked = computed(() => isNativeAPI.value && assetBillingMode.value==='wallet')
const textureOperation = computed(() => isGeneration.value || operation.value === 'retexture')
const nativeChoices=computed(()=>nativeOperations[protocol.value] || [])
const nativeSelected=computed(()=>nativeChoices.value.find(o=>o.id===nativeOperation.value) || nativeChoices.value[0])
const endpoint=computed(()=>isNativeAPI.value ? '/providers/'+protocol.value+(nativeSelected.value?.path || '') : selected.value.endpoint)
watch([protocol,nativeOperation,useNativeAPI],()=>{if(nativeChoices.value.length && !nativeChoices.value.some(o=>o.id===nativeOperation.value))nativeOperation.value=nativeChoices.value[0]!.id;nativeJSON.value=JSON.stringify(nativeSelected.value?.example || {},null,2)},{immediate:true})
function parseObject(text: string): RequestBody | null {
  try {
    const value = JSON.parse(text)
    return value && typeof value === 'object' && !Array.isArray(value) ? value : null
  } catch { return null }
}
const nativeBody = computed(() => parseObject(nativeJSON.value))
const extensions = computed(() => parseObject(extensionsJSON.value))
const models = computed(() => (assetCatalog.value || assetModels)[protocol.value]?.[operation.value] || [])
const needsPrompt = computed(() => !isAsset.value || ['text_to_3d','retexture'].includes(operation.value))
const needsImage = computed(() => (isAsset.value && operation.value==='image_to_3d') || ['responses','chat','claude'].includes(protocol.value))
const docId = computed(() => isNativeAPI.value ? 'compatibility' : isAsset.value ? 'assets' : protocol.value==='chat' ? 'responses' : protocol.value)
watch([protocol,operation], () => { model.value=isAsset.value ? models.value[0] || '' : selected.value.model; animation.value=protocol.value==='meshy' ? '0' : 'preset:biped:walk'; if(operation.value==='retexture')texture.value=true; diagnostic.value=''; diagnosticError.value=''; fileError.value='' })
watch(models, options => {
  if (isAsset.value && !options.includes(model.value)) model.value = options.includes(selected.value.model) ? selected.value.model : options[0] || ''
})
const formError = computed(() => {
  if (isNativeAPI.value) return nativeBody.value ? '' : '原生请求必须是有效 JSON 对象。'
  if(isAsset.value){
    if (!extensions.value) return '扩展参数必须是有效 JSON 对象。'
    if(textureOperation.value && (!formats.value.length || formats.value.some(f=>!formatChoices.value.includes(f))))return '请选择当前供应商支持的交付格式。'
    if(textureOperation.value && requiredComponents.value.length && !formats.value.includes('glb'))return '组件验证需要 GLB 格式。'
    if(textureOperation.value && !texture.value && requiredComponents.value.some(c=>c==='materials'||c==='textures'))return '必需材质或贴图时，请开启纹理生成。'
  }
  if(fileError.value) return fileError.value
  if(needsPrompt.value && !prompt.value.trim()) return '请输入提示词。'
  if(!isAsset.value && !model.value.trim()) return '请输入模型 ID。'
  if(isAsset.value && operation.value==='image_to_3d' && !image.value.trim()) return '请输入图片 URL 或选择图片。'
  if(isAsset.value && operation.value==='multi_image_to_3d' && (protocol.value==='tripo' ? !views.value[0] || views.value.filter(Boolean).length<2 : !views.value.some(Boolean))) return '请填写所需的多视图图片。Tripo 至少需要正面和另一个视角。'
  if(isAsset.value && !isGeneration.value && !source.value.trim()) return '请输入来源模型 URL 或任务 ID。'
  if(isAsset.value && operation.value==='animate' && (!source.value.startsWith('job_') || !animation.value.trim())) return '动画需要 Sup3API rig 任务 ID 和动作。'
  if(protocol.value==='meshy' && operation.value==='animate' && !animation.value.split(',').every(s=>/^\d+$/.test(s.trim()))) return 'Meshy 动作 ID 必须是非负整数。'
  return ''
})
const body = computed(() => isNativeAPI.value ? nativeBody.value || {} : buildRequest({
  protocol: protocol.value, model: model.value, prompt: prompt.value, image: image.value,
  operation: operation.value, images: protocol.value === 'tripo' ? views.value : views.value.filter(Boolean),
  source: source.value, texture: texture.value, pbr: pbr.value, animation: animation.value, native: false,
  formats: textureOperation.value ? formats.value : [],
  requiredComponents: textureOperation.value ? requiredComponents.value : [],
  extensions: extensions.value || {},
}))
const snippet = computed(() => language.value==='JSON' ? JSON.stringify(body.value,null,2) : language.value==='cURL' ? curlExample(endpoint.value,body.value,protocol.value==='claude') : sdkExample(endpoint.value,body.value,language.value==='Python'?'python':'javascript'))
async function readImage(event: Event) {
  fileError.value=''
  const file=(event.target as HTMLInputElement).files?.[0]
  if(!file)return
  if(file.size>10*1024*1024 || !['image/png','image/jpeg'].includes(file.type)){fileError.value='请选择不超过 10 MiB 的 PNG 或 JPEG。';return}
  try { image.value=await new Promise<string>((resolve,reject)=>{const reader=new FileReader();reader.onload=()=>resolve(String(reader.result));reader.onerror=reject;reader.readAsDataURL(file)}) } catch { fileError.value='图片读取失败，请重新选择。' }
}
function money(value: number) { return `$${value.toLocaleString('en-US',{minimumFractionDigits:4,maximumFractionDigits:8,useGrouping:false})}` }
function operationLabel(value: string) { return operations.find(op => op[0]===value)?.[1] || value }
function billingLabel(value: WalletBilling['status']) {
  return {estimate:'预估',held:'已冻结',review:'待核对',settled:'已结算',refunded:'已退回'}[value]
}
function walletBilling(value: unknown): WalletBilling | undefined {
  const billing = value as WalletBilling | null
  if (!billing || billing.unit!=='USD' || !['estimate','held','review','settled','refunded'].includes(billing.status)) return
  if (![billing.reserved,billing.charged,billing.refunded].every(n => typeof n==='number' && Number.isFinite(n) && n>=0)) return
  return billing
}
function jobCost(job: AssetJob) {
  if (job.billing) return ['held','review'].includes(job.billing.status) ? `冻结 ${money(job.billing.reserved)}` : `实扣 ${money(job.billing.charged)}`
  return providerCost(job)
}
function providerCost(job: AssetJob) {
  if (job.cost?.kind==='partially_reported' && Number.isFinite(job.cost.credits)) return `供应商已报告 ${job.cost.credits} credits，部分阶段费用待确认`
  if (job.cost?.kind==='reported' && Number.isFinite(job.cost.credits)) return `供应商 ${job.cost.credits} credits`
  return '供应商积分待确认'
}
function readJob(value: unknown): AssetJob {
  const job = value as AssetJob | null
  if (!job || !/^job_[A-Za-z0-9_-]{1,160}$/.test(job.id) || !job.request || typeof job.request.provider!=='string' || typeof job.request.operation!=='string' || typeof job.status!=='string' || typeof job.delivery_status!=='string') throw new Error('任务接口返回格式不正确。')
  return {...job, progress:Number.isFinite(job.progress) ? job.progress : 0, billing:walletBilling(job.billing), artifacts:Array.isArray(job.artifacts) ? job.artifacts.filter(a => a && typeof a.id==='string') : []}
}
function artifactPath(job: AssetJob, artifact: AssetArtifact) {
  if (!/^job_[A-Za-z0-9_-]{1,160}$/.test(job.id) || !/^[A-Za-z0-9_-]{1,160}$/.test(artifact.id)) return ''
  const path = `/v1/assets/jobs/${job.id}/artifacts/${artifact.id}`
  // Download only the gateway-owned route; never attach a key to a provider URL.
  return artifact.url===path ? path : ''
}
let controller: AbortController | undefined
function cancelCheck() { controller?.abort(); controller=undefined; busy.value=false }
function diagnose(quote: boolean) { return runCheck(quote ? 'quote' : isAsset.value ? 'capabilities' : 'models') }
async function runCheck(kind: CheckKind, job?: AssetJob, artifact?: AssetArtifact) {
  if (busy.value || !apiKey.value.trim()) return
  const task = ['jobs','job','artifact'].includes(kind)
  if (task) taskError.value=''
  else { diagnostic.value=''; diagnosticError.value=''; quoteBilling.value=null }
  const path = kind==='artifact' && job && artifact ? artifactPath(job,artifact)
    : kind==='job' && job ? `/v1/assets/jobs/${encodeURIComponent(job.id)}`
    : {models:'/v1/models',capabilities:'/v1/assets/capabilities',quote:'/v1/assets/quotes',jobs:'/v1/assets/jobs'}[kind as 'models'|'capabilities'|'quote'|'jobs']
  if (!path) return
  const requestController = new AbortController()
  controller=requestController; busy.value=true
  const requestBody = kind==='quote' ? JSON.stringify(body.value) : undefined
  const timer=setTimeout(()=>requestController.abort(),kind==='artifact' ? 5*60*1000 : 20000)
  try {
    const response=await fetch(path,{method:kind==='quote'?'POST':'GET',headers:{Authorization:`Bearer ${apiKey.value.trim()}`,...(kind==='quote'?{'Content-Type':'application/json'}:{})},body:requestBody,signal:requestController.signal,credentials:'omit',redirect:'error'})
    if (controller!==requestController || requestController.signal.aborted) return
    if (kind==='artifact' && response.ok && job && artifact) {
      const blob=await response.blob()
      if (controller!==requestController || requestController.signal.aborted) return
      const format=/^(glb|fbx|obj|stl|usdz|3mf|png|jpg|jpeg|webp|json|zip)$/.test(artifact.format || '') ? artifact.format : 'bin'
      saveBlob(blob,`${job.id}-${artifact.id}.${format}`)
      return
    }
    if (!(response.headers.get('content-type') || '').includes('json')) throw new Error('接口未启用或服务未返回 JSON，请联系管理员确认配置。')
    const data=await response.json()
    if (controller!==requestController || requestController.signal.aborted) return
    if (!response.ok) throw new Error(`HTTP ${response.status}: ${data.error?.message || data.message || '请求失败'}`)
    if (kind==='jobs') {
      if (!Array.isArray(data.jobs)) throw new Error('任务接口返回格式不正确。')
      jobs.value=data.jobs.map(readJob); currentJob.value=null
    } else if (kind==='job') {
      currentJob.value=readJob(data)
      if (jobs.value) jobs.value=jobs.value.map(row => row.id===currentJob.value!.id ? currentJob.value! : row)
    } else if (kind==='capabilities') {
      if (!Array.isArray(data.providers)) throw new Error('能力接口返回格式不正确。')
      const catalog: Record<string,Record<string,string[]>>={}
      for (const provider of data.providers) {
        if (!provider || !['tripo','meshy'].includes(provider.provider)) continue
        catalog[provider.provider]=Object.fromEntries(Object.entries(provider.models_by_operation || {}).filter(([,values]) => Array.isArray(values)).map(([operation,values]) => [operation,[...new Set((values as unknown[]).filter((v): v is string => typeof v==='string').map(v=>v.trim()).filter(Boolean))]]))
      }
      assetCatalog.value=catalog
      assetBillingMode.value=data.billing==='wallet' || data.billing==='provider_native_credits' ? data.billing : null
      diagnostic.value=JSON.stringify(data,null,2)
    } else if (kind==='models') {
      if (!Array.isArray(data.data)) throw new Error('模型接口返回格式不正确。')
      const ids = data.data.map((m: {id?:unknown} | null) => m?.id).filter((id:unknown):id is string => typeof id==='string' && !!id.trim())
      liveModels.value = [...new Set<string>(ids)]
      diagnostic.value=JSON.stringify(data,null,2)
    } else if (kind==='quote' && requestBody===JSON.stringify(body.value)) {
      quoteBilling.value=walletBilling(data.billing) || null
      if (quoteBilling.value) assetBillingMode.value='wallet'
      diagnostic.value=JSON.stringify(data,null,2)
    }
  } catch(error) {
    if (controller!==requestController) return
    const message=requestController.signal.aborted ? '查询超时，请重试。' : error instanceof Error ? error.message : '查询失败'
    if (task) taskError.value=message
    else diagnosticError.value=message
  } finally {
    clearTimeout(timer)
    if (controller===requestController) { controller=undefined; busy.value=false }
  }
}
watch(apiKey,()=>{
  cancelCheck(); assetCatalog.value=null; assetBillingMode.value=null; liveModels.value=null
  jobs.value=null; currentJob.value=null; taskError.value=''; diagnostic.value=''; diagnosticError.value=''; quoteBilling.value=null
},{flush:'sync'})
watch([protocol,operation,useNativeAPI],()=>{cancelCheck();diagnostic.value='';diagnosticError.value='';quoteBilling.value=null},{flush:'sync'})
watch(body,()=>{
  if (quoteBilling.value) diagnostic.value=''
  quoteBilling.value=null
})
onBeforeUnmount(()=>{cancelCheck();apiKey.value=''})
</script>

<style scoped>
.ag-asset-jobs { margin-top: 20px; }
.ag-asset-jobs h3 { margin: 0; }
.ag-asset-jobs td { min-width: 120px; }
.ag-asset-jobs small { display: block; color: var(--ag-muted); font-size: 11px; }
.ag-job-link { border: 0; background: none; padding: 0; text-align: left; cursor: pointer; overflow-wrap: anywhere; }
.ag-job-detail { border-top: 1px solid var(--ag-line); margin-top: 20px; padding-top: 20px; overflow-wrap: anywhere; }
.ag-job-facts { display: flex; flex-wrap: wrap; gap: 16px 28px; margin: 18px 0; font-size: 12px; }
.ag-job-facts dt { color: var(--ag-muted); font-size: 11px; }
.ag-job-facts dd { margin: 4px 0 0; }
.ag-job-files { list-style: none; padding: 0; margin: 18px 0 0; }
.ag-job-files li { display: flex; flex-wrap: wrap; align-items: center; gap: 12px; padding: 10px 0; font-size: 12px; }
.ag-job-files small { width: 100%; }
</style>
