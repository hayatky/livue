# 第三者のソフトウェア

Livue の自作部分には [MIT License](LICENSE) を適用します。各依存ソフトウェアのライセンスはそれぞれの配布元に従います。

- [Tailwind CSS](https://github.com/tailwindlabs/tailwindcss) を CSS の生成に使用します。[MIT ライセンスと著作権表示](ui/LICENSE.tailwindcss)を収録しています。
- [Vue 3](https://vuejs.org/) と [Reka UI](https://reka-ui.com/) を使い、[shadcn-vue](https://www.shadcn-vue.com/) の Button を用途に合わせて変更しています。[shadcn-vue の MIT ライセンス](ui/LICENSE.shadcn-vue)を収録しています。
- Vite が JavaScript に含めた依存パッケージのライセンスを `ui/dist/licenses.md` に生成します。起動したアプリの `/licenses.md` からも参照できます。
- [MediaMTX](https://github.com/bluenviron/mediamtx) は Docker Compose が取得する別のコンテナで動作します。
- [FFmpeg](https://ffmpeg.org/legal.html) は Docker のビルド時に Alpine Linux のパッケージからインストールされます。Livue は外部プロセスとして起動します。利用するライブラリやビルド設定によって適用されるライセンスが異なります。

このソース配布物には、コンテナイメージ、受信サーバー、放送の映像・音声を含めていません。イメージや実行ファイルを再配布する場合は、含まれるソフトウェアごとの条件を確認してください。
