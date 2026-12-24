// FlyonUI's packaged entry imports its package.json without an import attribute,
// which Node 24 refuses when Nuxt's OG image renderer loads the Tailwind plugin
// natively. This local wrapper mirrors that entry without the version import and
// keeps FlyonUI's built-in themes off, since DownRadar registers its own light
// and dark themes in main.css.
import { plugin } from 'flyonui/functions/plugin.js'
import variables from 'flyonui/functions/variables.js'
import { base, components, utilities } from 'flyonui/imports.js'

export default plugin.withOptions(
  (options = {}) => {
    return ({ addBase, addComponents, addUtilities }) => {
      const { include, exclude, prefix = '' } = options
      const shouldIncludeItem = (name) => {
        if (include && exclude) return include.includes(name) && !exclude.includes(name)
        if (include) return include.includes(name)
        if (exclude) return !exclude.includes(name)
        return true
      }

      for (const [name, item] of Object.entries(base)) {
        if (shouldIncludeItem(name)) item({ addBase, prefix })
      }
      for (const [name, item] of Object.entries(components)) {
        if (shouldIncludeItem(name)) item({ addComponents, prefix })
      }
      for (const [name, item] of Object.entries(utilities)) {
        if (shouldIncludeItem(name)) item({ addUtilities, prefix })
      }
    }
  },
  () => ({
    theme: {
      extend: variables,
    },
  }),
)
