import { computed, ref, watch, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { getModelReasoning } from '@/api/admin/accounts'

const fallback = ['low', 'medium', 'high']
const labels: Record<string, string> = {
  none: 'None', minimal: 'Minimal', low: 'Low', medium: 'Medium',
  high: 'High', xhigh: 'XHigh', max: 'Max', ultra: 'Ultra'
}

// The server resolves account aliases and passthrough before looking up capabilities.
export function useAccountTestReasoning(
  accountId: () => number | null | undefined,
  modelId: () => string,
  effort: Ref<string>,
  mode: 'manual' | 'scheduled'
) {
  const { t } = useI18n()
  const reasoningLevels = ref<string[]>(fallback)
  const reasoningOptions = computed(() => reasoningLevels.value.map(value => ({
    value,
    label: labels[value] ? t(`admin.accounts.pelicanTest.reasoning${labels[value]}`) : value
  })))

  watch([accountId, () => modelId().trim()], ([id, model], previous, onCleanup) => {
    if (!id || !model) return
    let stale = false
    const scheduled = mode === 'scheduled'
    const planFallback = () => effort.value && !fallback.includes(effort.value) ? [...fallback, effort.value] : fallback
    const load = async () => {
      try {
        const result = await getModelReasoning(id, model)
        if (stale) return
        // Empty means unknown/unsupported, not a request to rewrite a previously saved plan to 'none'.
        if (scheduled && !result.supported_reasoning_levels.length) {
          reasoningLevels.value = planFallback()
          return
        }
        const levels = result.supported_reasoning_levels.length ? result.supported_reasoning_levels : ['none']
        reasoningLevels.value = levels
        if (scheduled && levels.includes(effort.value)) return
        const next = levels.includes(result.default_reasoning_level) ? result.default_reasoning_level : levels[0]
        if (next !== effort.value) effort.value = next
      } catch {
        if (stale) return
        // A temporary discovery failure must not overwrite a saved plan.
        reasoningLevels.value = scheduled ? planFallback() : fallback
        if (!scheduled && !fallback.includes(effort.value)) effort.value = 'medium'
      }
    }
    // Scheduled forms use free-text model fields. Ignore stale responses even on failure.
    const timer = scheduled && previous[1] ? setTimeout(load, 200) : undefined
    onCleanup(() => { stale = true; clearTimeout(timer) })
    if (timer === undefined) void load()
  }, { immediate: true })

  return { reasoningLevels, reasoningOptions }
}
