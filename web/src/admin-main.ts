import { createApp } from 'vue'
import AdminApp from './AdminApp.vue'
import { installPressFeedback } from './ui/motion'
import { applySiteDocument, loadPublicSite } from './site/settings'

applySiteDocument()
void loadPublicSite()
installPressFeedback()
createApp(AdminApp).mount('#app')
