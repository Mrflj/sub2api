import { createPinia, setActivePinia } from 'pinia'
import { beforeEach as setupPiniaBeforeEach } from 'vitest'
setupPiniaBeforeEach(() => setActivePinia(createPinia()))
import { describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { getModelReasoning } from '@/api/admin/accounts'
vi.mock('@/api/admin/accounts', async () => ({
  ...await vi.importActual<typeof import('@/api/admin/accounts')>('@/api/admin/accounts'), getModelReasoning: vi.fn()
}))
import PelicanTestFields from '../PelicanTestFields.vue'
import { CANDY_PROMPT } from '@/utils/intelligenceTest'
vi.mock('vue-i18n', async () => ({ ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'), useI18n: () => ({ t: (key: string) => key }) }))
const SelectStub = { name: 'Select', props: ['modelValue', 'options'], emits: ['update:modelValue'], template: '<div class="select-stub" />' }
const config = { question_kind: 'pelican' as const, prompt: 'draw a pelican', reasoning_effort: 'high', parallel_count: 4 }
function render(modelValue: Record<string, unknown> = config, modelId = '') {
  return mount(PelicanTestFields, { props: { modelValue: modelValue as any, accountId: 42, modelId }, global: { stubs: { Select: SelectStub, TextArea: true, Input: true } } })
}
describe('PelicanTestFields question kinds', () => {
  it('keeps the saved effort, resolves the plan model, and cancels stale lookups', async () => {
    vi.useFakeTimers()
    const levels = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra']
    let resolveOld!: (result: Awaited<ReturnType<typeof getModelReasoning>>) => void
    const lookup = vi.mocked(getModelReasoning).mockReset()
      .mockReturnValueOnce(new Promise(resolve => { resolveOld = resolve }))
      .mockResolvedValue({ supported_reasoning_levels: levels, default_reasoning_level: 'medium' })
    const wrapper = render({ ...config, reasoning_effort: 'max' }, 'prior')
    try {
      await wrapper.setProps({ modelId: 'gpt-6.3' })
      await wrapper.setProps({ modelId: 'gpt-6.3-astra' })
      await vi.advanceTimersByTimeAsync(250)
      resolveOld({ supported_reasoning_levels: ['low'], default_reasoning_level: 'low' })
      await flushPromises()
      expect(lookup.mock.calls).toEqual([[42, 'prior'], [42, 'gpt-6.3-astra']])
      const select = wrapper.findAllComponents(SelectStub)[1]
      expect(select.props('options').map((option: { value: string }) => option.value)).toEqual(levels)
      expect(select.props('options')[5].label).toBe('admin.accounts.pelicanTest.reasoningXHigh')
      expect(select.props('modelValue')).toBe('max')
      expect(wrapper.emitted('update:modelValue')).toBeUndefined()
      select.vm.$emit('update:modelValue', 'ultra')
      expect(wrapper.emitted('update:modelValue')?.[0]?.[0]).toMatchObject({ reasoning_effort: 'ultra' })
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })
  it('does not rewrite a scheduled model with missing capabilities to none', async () => {
    vi.mocked(getModelReasoning).mockResolvedValueOnce({ supported_reasoning_levels: [], default_reasoning_level: '' })
    const wrapper = render(config, 'custom-model')
    await flushPromises()
    expect(wrapper.findAllComponents(SelectStub)[1].props('modelValue')).toBe('high')
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
  })
  it('keeps the saved level on catalog errors and skips probes', async () => {
    const lookup = vi.mocked(getModelReasoning).mockReset().mockRejectedValue(new Error('offline'))
    const wrapper = render({ ...config, reasoning_effort: 'ultra' }, 'gpt-6.3-astra')
    await flushPromises()
    expect(wrapper.findAllComponents(SelectStub)[1].props('options')).toContainEqual(expect.objectContaining({ value: 'ultra' }))
    expect(wrapper.emitted('update:modelValue')).toBeUndefined()
    wrapper.unmount()
    const probe = render({ ...config, question_kind: 'state_probe' }, 'gpt-6.3-astra')
    await flushPromises()
    expect(lookup).toHaveBeenCalledTimes(1)
    probe.unmount()
  })
  it('offers the state probe and switches to a prompt-free single run', async () => {
    const wrapper = render()
    expect(wrapper.find('text-area-stub').exists()).toBe(true)
    const question = wrapper.findAllComponents(SelectStub)[0]
    expect(question.props('options').map((o: { value: string }) => o.value)).toEqual(['candy', 'pelican', 'state_probe'])
    question.vm.$emit('update:modelValue', 'state_probe')
    expect(wrapper.emitted('update:modelValue')?.[0]).toEqual([{ ...config, prompt_mode: 'custom', question_kind: 'state_probe', prompt: '', parallel_count: 1, reasoning_effort: 'high' }])
    wrapper.unmount()
  })
  it('hides the question and parallel fields for probe plans and restores them for candy', async () => {
    const wrapper = render({ ...config, prompt_mode: 'custom', question_kind: 'state_probe', prompt: '', parallel_count: 1 })
    expect(wrapper.find('[data-testid="state-probe-hint"]').exists()).toBe(true)
    expect(wrapper.find('text-area-stub').exists()).toBe(false)
    expect(wrapper.findAllComponents(SelectStub)).toHaveLength(1)
    wrapper.findAllComponents(SelectStub)[0].vm.$emit('update:modelValue', 'candy')
    expect(wrapper.emitted('update:modelValue')?.[0]?.[0]).toMatchObject({ question_kind: 'candy', prompt: CANDY_PROMPT })
    wrapper.unmount()
  })
})
