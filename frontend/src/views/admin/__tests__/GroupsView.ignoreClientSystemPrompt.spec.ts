import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { AdminGroup } from '@/types'
import GroupsView from '@/views/admin/GroupsView.vue'

const mocks = vi.hoisted(() => ({
  listGroups: vi.fn(),
  createGroup: vi.fn(),
  updateGroup: vi.fn(),
  getModelAllowlistCandidates: vi.fn(),
  getUsageSummary: vi.fn(),
  getCapacitySummary: vi.fn(),
  getLiveCapability: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    groups: {
      list: mocks.listGroups,
      create: mocks.createGroup,
      update: mocks.updateGroup,
      getModelAllowlistCandidates: mocks.getModelAllowlistCandidates,
      getUsageSummary: mocks.getUsageSummary,
      getCapacitySummary: mocks.getCapacitySummary,
      getLiveCapability: mocks.getLiveCapability,
      getAll: vi.fn().mockResolvedValue([]),
      duplicate: vi.fn(),
      delete: vi.fn(),
      updateSortOrder: vi.fn()
    },
    accounts: { list: vi.fn(), getById: vi.fn() }
  }
}))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess: mocks.showSuccess, showError: mocks.showError }) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isSimpleMode: false }) }))
vi.mock('@/stores/onboarding', () => ({
  useOnboardingStore: () => ({ isCurrentStep: vi.fn(() => false), nextStep: vi.fn() })
}))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const baseGroup = {
  id: 42, name: 'Claude Code', description: null, platform: 'anthropic', rate_multiplier: 1, rpm_limit: 0,
  is_exclusive: false, status: 'active', subscription_type: 'standard',
  daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: null,
  allow_image_generation: false, allow_batch_image_generation: false,
  peak_rate_enabled: false, peak_start: '', peak_end: '', peak_rate_multiplier: 1,
  claude_code_only: false, fallback_group_id: null, fallback_group_id_on_invalid_request: null,
  allow_messages_dispatch: false, require_oauth_only: false, require_privacy_set: false,
  force_openai_fast: false, free_openai_fast: false, free_openai_ultrafast: false, stream_only: true, ignore_client_system_prompt: true,
  model_routing: null, model_routing_enabled: false, mcp_xml_inject: true, supported_model_scopes: [],
  account_count: 1, active_account_count: 1, rate_limited_account_count: 0, sort_order: 10,
  created_at: '2026-09-24T00:00:00Z', updated_at: '2026-09-24T00:00:00Z'
} as unknown as AdminGroup

// 同时渲染名称列和操作列，才能看到「仅流式」标记
const DataTableStub = defineComponent({
  props: { data: { type: Array, default: () => [] } },
  template: `<div><div v-for="row in data" :key="row.id" :data-testid="'group-row-' + row.id">
    <slot name="cell-name" :value="row.name" :row="row" /><slot name="cell-actions" :row="row" />
  </div></div>`
})

function mountView() {
  return mount(GroupsView, {
    global: {
      stubs: {
        NewFeatureBadge: true,
        AppLayout: defineComponent({ template: '<main><slot /></main>' }),
        TablePageLayout: defineComponent({ template: '<section><slot name="filters" /><slot name="table" /><slot name="pagination" /></section>' }),
        DataTable: DataTableStub,
        BaseDialog: defineComponent({ props: { show: Boolean }, template: '<div v-if="show"><slot /><slot name="footer" /></div>' }),
        Pagination: true, ConfirmDialog: true, EmptyState: true, Select: true, PlatformIcon: true, Icon: true,
        GroupCapacityBadge: true, GroupRateMultipliersModal: true, GroupRPMOverridesModal: true, VueDraggable: true
      }
    }
  })
}

const buttonByText = (wrapper: ReturnType<typeof mountView>, text: string) =>
  wrapper.findAll('button').find((button) => button.text() === text)

describe('GroupsView ignore client system prompt switch', () => {
  beforeEach(() => {
    localStorage.clear()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.clearAllMocks()
    mocks.listGroups.mockResolvedValue({ items: [baseGroup], total: 1, page: 1, page_size: 20, pages: 1 })
    mocks.createGroup.mockResolvedValue(baseGroup)
    mocks.updateGroup.mockResolvedValue(baseGroup)
    mocks.getModelAllowlistCandidates.mockResolvedValue([])
    mocks.getUsageSummary.mockResolvedValue([])
    mocks.getCapacitySummary.mockResolvedValue([])
    mocks.getLiveCapability.mockResolvedValue({ supported: false })
  })
  afterEach(() => vi.restoreAllMocks())

  for (const platform of ['anthropic', 'openai']) {
    it(`creates ${platform} with default-off switch and saves enabled value`, async () => {
      const wrapper = mountView()
      await flushPromises()
      await buttonByText(wrapper, 'admin.groups.createGroup')!.trigger('click')
      await flushPromises()
      const select = wrapper.findAllComponents({ name: 'Select' }).find(c => c.attributes('data-tour') === 'group-form-platform')!
      select.vm.$emit('update:modelValue', platform)
      await flushPromises()
      const toggle = wrapper.get('[data-testid="create-ignore-client-system-prompt"] button[role="switch"]')
      expect(toggle.attributes('aria-checked')).toBe('false')
      await toggle.trigger('click')
      await wrapper.get('#create-group-form input[type="text"]').setValue('System policy')
      await wrapper.get('#create-group-form').trigger('submit')
      await flushPromises()
      expect(mocks.createGroup).toHaveBeenCalledWith(expect.objectContaining({ platform, ignore_client_system_prompt: true }))
      wrapper.unmount()
    })

    it(`edits saved ${platform} value and persists turning it off`, async () => {
      mocks.listGroups.mockResolvedValue({ items: [{ ...baseGroup, platform }], total: 1, page: 1, page_size: 20, pages: 1 })
      const wrapper = mountView()
      await flushPromises()
      await wrapper.get('[data-testid="group-row-42"]').findAll('button').find(b => b.text() === 'common.edit')!.trigger('click')
      await flushPromises()
      const toggle = wrapper.get('[data-testid="edit-ignore-client-system-prompt"] button[role="switch"]')
      expect(toggle.attributes('aria-checked')).toBe('true')
      await toggle.trigger('click')
      await wrapper.get('#edit-group-form').trigger('submit')
      await flushPromises()
      expect(mocks.updateGroup).toHaveBeenCalledWith(42, expect.objectContaining({ ignore_client_system_prompt: false }))
      wrapper.unmount()
    })
  }

  it('hides and resets the switch on unsupported platforms', async () => {
    const wrapper = mountView()
    await flushPromises()
    await buttonByText(wrapper, 'admin.groups.createGroup')!.trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="create-ignore-client-system-prompt"] button[role="switch"]').trigger('click')
    const select = wrapper.findAllComponents({ name: 'Select' }).find(c => c.attributes('data-tour') === 'group-form-platform')!
    select.vm.$emit('update:modelValue', 'gemini')
    await flushPromises()
    expect(wrapper.find('[data-testid="create-ignore-client-system-prompt"]').exists()).toBe(false)
    await wrapper.get('#create-group-form input[type="text"]').setValue('Gemini')
    await wrapper.get('#create-group-form').trigger('submit')
    await flushPromises()
    expect(mocks.createGroup).toHaveBeenCalledWith(expect.objectContaining({ platform: 'gemini', ignore_client_system_prompt: false }))
    wrapper.unmount()
  })
})
