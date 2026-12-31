import { createApp } from 'vue'
import App from './App.vue'
import { installPressFeedback } from './ui/motion'
import { applySiteDocument, loadPublicSite } from './site/settings'

applySiteDocument()
void loadPublicSite()
installPressFeedback()
createApp(App).mount('#app')
