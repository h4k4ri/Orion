import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';

export default defineConfig({
  site: 'http://localhost:4321',
  integrations: [
    starlight({
      title: 'Orion Cloud',
      description: 'Infraestrutura cloud própria, extensível e soberana.',
      logo: {
        src: './src/assets/orion-icon.svg',
        alt: 'Orion Cloud',
      },
      favicon: '/orion-icon.svg',
      social: [
        {
          icon: 'github',
          label: 'GitHub',
          href: 'https://github.com/horizon/orion',
        },
      ],
      sidebar: [
        {
          label: 'Comece Aqui',
          items: [
            { label: 'Início', link: '/' },
            { slug: 'getting-started/overview' },
          ],
        },
        {
          label: 'Arquitetura',
          items: [{ autogenerate: { directory: 'architecture' } }],
        },
        {
          label: 'Serviços',
          items: [{ autogenerate: { directory: 'services' } }],
        },
        {
          label: 'Referência',
          items: [{ autogenerate: { directory: 'reference' } }],
        },
        {
          label: 'API Reference',
          link: '/api-reference/',
        },
      ],
    }),
  ],
});
