import { createApp } from 'vue'
import { createPinia } from 'pinia'
import {
  ElButton, ElCheckbox, ElConfigProvider, ElDialog, ElForm, ElFormItem, ElInput,
  ElInputNumber, ElOption, ElPagination, ElProgress, ElRadio, ElRadioGroup, ElSelect,
  ElSwitch, ElTable, ElTableColumn, ElTabPane, ElTabs, ElTag,
} from 'element-plus'
import App from './App.vue'
import router from './router'
import './element-plus.scss'
import './style.scss'

const app = createApp(App).use(createPinia()).use(router)
for (const component of [
  ElButton, ElCheckbox, ElConfigProvider, ElDialog, ElForm, ElFormItem, ElInput,
  ElInputNumber, ElOption, ElPagination, ElProgress, ElRadio, ElRadioGroup, ElSelect,
  ElSwitch, ElTable, ElTableColumn, ElTabPane, ElTabs, ElTag,
]) app.use(component)
app.mount('#app')
