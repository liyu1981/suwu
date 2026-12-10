cd ~/suwu-dev
pnpm build
cd -
suwu daemon stop
cp ~/suwu-dev/suwu ~/.local/bin/
suwu daemon start
