import { cx } from '@/components/ui';

export function BrandMark({ className }: { className?: string }) {
    return (
        <img
            src="/brand/icon.svg"
            alt="Noria CRM"
            width={512}
            height={512}
            className={cx('size-8 shrink-0', className)}
        />
    );
}

export function Logo({
    className,
    onDark = false,
    tagline = false,
}: {
    className?: string;
    onDark?: boolean;
    tagline?: boolean;
}) {
    const file = tagline ? 'logo-tagline' : 'logo';
    const size = tagline ? { width: 796, height: 220 } : { width: 700, height: 160 };
    const classes = cx('h-8 w-auto shrink-0', className);

    if (onDark) {
        return <img src={`/brand/${file}-light.svg`} alt="Noria CRM" {...size} className={classes} />;
    }

    return (
        <span className="inline-flex">
            <img src={`/brand/${file}.svg`} alt="Noria CRM" {...size} className={cx(classes, 'dark:hidden')} />
            <img
                src={`/brand/${file}-light.svg`}
                alt=""
                aria-hidden
                {...size}
                className={cx(classes, 'hidden dark:block')}
            />
        </span>
    );
}
